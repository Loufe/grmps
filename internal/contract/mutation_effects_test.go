package contract_test

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestNativeMutationEffectsContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	observed, observer := observeNativeMutationEffects(t, s)
	t.Run("event type changes verify all referring people", func(t *testing.T) {
		checkNativeEventTypeEffects(t, s, observed, observer)
	})
	t.Run("event links preserve explicit intent after native person effects", func(t *testing.T) {
		checkNativeLinkedEventIntent(t, s, observed, observer)
	})
	t.Run("saved event effects refresh person guards before pending edit recovery", func(t *testing.T) {
		checkNativeSavedEventGuardRecovery(t, s, observed, observer)
	})
	t.Run("per-subject event references preserve private evidence and custom types", func(t *testing.T) { checkNativePerSubjectEventParticipationMetadata(t, s) })
	t.Run("family native effects and planned verification are deduplicated", func(t *testing.T) {
		checkNativeFamilyMutationEffects(t, s, observed, observer)
	})
}

func checkNativeEventTypeEffects(t *testing.T, s, observed session, observer *nativeMutationObserver) {
	t.Helper()
	first := s.written(t, "", "people", "create", "--given", "First event subject", "--attribute", "Occupation=Weaver")
	second := s.written(t, "", "people", "create", "--given", "Second event subject")
	witness := s.written(t, "", "people", "create", "--given", "Event witness")
	source := s.written(t, "", "sources", "create", "--title", "Event evidence")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "41")
	s.command(t, "", "notes", "create", "--text", "Preserve the research note", "--to", "person:"+first.Str("handle"))
	s.command(t, "", "events", "create", "--type", "Residence", "--date", "1800", "--to", "person:"+second.Str("handle"))
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1840", "--to", "person:"+witness.Str("handle"), "--primary", "birth")
	event := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1850", "--description", "Shared event evidence", "--to", "person:"+first.Str("handle"), "--primary", "birth")
	s.command(t, "", "events", "attach", event.Str("handle"), "--to", "person:"+second.Str("handle"), "--primary", "birth")
	// Native sorting establishes a retained index different from explicit attachment's first-reference selection.
	s.reviewedOrder(t, "people", "sort-events", second.Str("handle"))
	s.command(t, "", "events", "attach", event.Str("handle"), "--to", "person:"+witness.Str("handle"), "--role", "Witness")
	patch := fmt.Sprintf(`event_ref_list={"match":{"ref":%q,"role":"Primary"},"value":{"private":true,"attribute_list":[{"type":"Detail","value":"Preserve reference evidence","citation_list":[%q]}]}}`, event.Str("handle"), citation.Str("handle"))
	s.command(t, "", "people", "edit", first.Str("handle"), "--link-replace", patch)
	firstBefore := s.stored(t, resource.People, first.Str("handle"))
	secondBefore := s.stored(t, resource.People, second.Str("handle"))
	witnessBefore := s.stored(t, resource.People, witness.Str("handle"))
	if firstBefore.Str("birth_ref_index") != "0" || secondBefore.Str("birth_ref_index") != "1" || witnessBefore.Str("birth_ref_index") != "0" {
		t.Fatal("fixture did not establish distinct primary indices", firstBefore, secondBefore, witnessBefore)
	}
	want := map[string]string{"event/" + event.Str("handle"): "updated", "person/" + first.Str("handle"): "updated", "person/" + second.Str("handle"): "updated"}
	observer.reset()
	checkNativeEventLimitBeforeWrite(t, observed, observer, event.Str("handle"))
	// The bound counts the witness too, although its indices do not change.
	residence := observed.command(t, "", "events", "edit", event.Str("handle"), "--type", "Residence", "--result", "diff", "--max-record-changes", "4")
	assertNativeMutationEffects(t, residence, "updated", want, observer)
	assertMutationIndexDiff(t, residence, first.Str("handle"), "birth_ref_index", "0", "-1")
	assertMutationIndexDiff(t, residence, second.Str("handle"), "birth_ref_index", "1", "-1")
	for _, before := range []resource.Object{firstBefore, secondBefore} {
		after := s.stored(t, resource.People, before.Str("handle"))
		if after.Str("birth_ref_index") != "-1" || after.Str("death_ref_index") != "-1" {
			t.Fatal("native Birth to Residence did not clear the selected indices", after)
		}
		assertMutationPreservedFields(t, before, after, "birth_ref_index", "death_ref_index")
	}
	assertMutationPreservedFields(t, witnessBefore, s.stored(t, resource.People, witness.Str("handle")))
	if s.stored(t, resource.Events, event.Str("handle")).Str("type") != "Residence" {
		t.Fatal("event type readback differs from the reported change")
	}

	observer.reset()
	death := observed.command(t, "", "events", "edit", event.Str("handle"), "--type", "Death", "--result", "diff")
	assertNativeMutationEffects(t, death, "updated", want, observer)
	assertMutationIndexDiff(t, death, first.Str("handle"), "death_ref_index", "-1", "0")
	assertMutationIndexDiff(t, death, second.Str("handle"), "death_ref_index", "-1", "1")
	for i, before := range []resource.Object{firstBefore, secondBefore} {
		after := s.stored(t, resource.People, before.Str("handle"))
		if after.Str("birth_ref_index") != "-1" || after.Str("death_ref_index") != fmt.Sprint(i) {
			t.Fatal("native Residence to Death did not select the correct reference", after)
		}
		assertMutationPreservedFields(t, before, after, "birth_ref_index", "death_ref_index")
	}
	assertMutationPreservedFields(t, witnessBefore, s.stored(t, resource.People, witness.Str("handle")))
	beforeDescription := s.stored(t, resource.Events, event.Str("handle"))
	peopleBeforeDescription := []resource.Object{s.stored(t, resource.People, first.Str("handle")), s.stored(t, resource.People, second.Str("handle")), s.stored(t, resource.People, witness.Str("handle"))}
	observer.reset()
	description := observed.command(t, "", "events", "edit", event.Str("handle"), "--description", "Corrected shared event evidence", "--result", "diff")
	assertNativeMutationEffects(t, description, "updated", map[string]string{"event/" + event.Str("handle"): "updated"}, observer)
	afterDescription := s.stored(t, resource.Events, event.Str("handle"))
	if afterDescription.Str("type") != "Death" || afterDescription.Str("description") != "Corrected shared event evidence" {
		t.Fatal("description edit lost event type or text", afterDescription)
	}
	assertMutationPreservedFields(t, beforeDescription, afterDescription, "description")
	for _, before := range peopleBeforeDescription {
		if !reflect.DeepEqual(before, s.stored(t, resource.People, before.Str("handle"))) {
			t.Fatal("an event description edit spuriously changed a referring person", before)
		}
	}
}

func checkNativeEventLimitBeforeWrite(t *testing.T, s session, observer *nativeMutationObserver, handle string) {
	t.Helper()
	var output, diagnostic bytes.Buffer
	args := append(slices.Clone(s.base), "events", "edit", handle, "--type", "Residence", "--max-record-changes", "2")
	err := cli.Run(t.Context(), "contract-test", args, cli.Streams{In: strings.NewReader(""), Out: &output, Err: &diagnostic}, s.env)
	if err == nil || !strings.Contains(err.Error(), "--max-record-changes 2") {
		t.Fatal("native event effect cap did not reject the whole write", err, output.String(), diagnostic.String())
	}
	observer.mu.Lock()
	writes := observer.writes
	observer.mu.Unlock()
	if writes != 0 || s.stored(t, resource.Events, handle).Str("type") != "Birth" {
		t.Fatal("oversized native event edit was partly applied", writes)
	}
}

func checkNativeLinkedEventIntent(t *testing.T, s, observed session, observer *nativeMutationObserver) {
	t.Helper()
	first := s.written(t, "", "people", "create", "--given", "First compound event subject", "--attribute", "Occupation=Printer")
	second := s.written(t, "", "people", "create", "--given", "Second compound event subject")
	s.command(t, "", "events", "create", "--type", "Residence", "--date", "1900", "--to", "person:"+first.Str("handle"))
	event := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1880", "--to", "person:"+first.Str("handle"), "--to", "person:"+second.Str("handle"), "--primary", "birth")
	note := s.written(t, "", "notes", "create", "--text", "Compound event reference evidence")
	patch := fmt.Sprintf(`event_ref_list={"match":{"ref":%q,"role":"Primary"},"value":{"private":true,"note_list":[%q]}}`, event.Str("handle"), note.Str("handle"))
	s.command(t, "", "people", "edit", first.Str("handle"), "--link-replace", patch)
	before := []resource.Object{s.stored(t, resource.People, first.Str("handle")), s.stored(t, resource.People, second.Str("handle"))}
	want := map[string]string{"event/" + event.Str("handle"): "updated", "person/" + first.Str("handle"): "updated", "person/" + second.Str("handle"): "updated"}
	// Typed PUT cannot preserve these pre-event person snapshots; refuse the combined plan before changing the event.
	mutation, err := (write.MutationInput{Kind: resource.Events, Ref: event.Str("handle"), Input: resource.Object{"type": "Residence"}}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := mutation.PlanEvent(t.Context(), resource.NewLookup(s.client), []planmodel.EventLinkInput{{To: "person:" + first.Str("handle"), Input: resource.Object{"role": "Witness"}}, {To: "person:" + second.Str("handle"), Input: resource.Object{"role": "Witness"}}})
	if err != nil {
		t.Fatal(err)
	}
	observer.reset()
	writer := s.connect(t, observed.base[1], 30*time.Second)
	client := writer.Client()
	if _, err := testWriteRuntime(t, writer).ApplyMutationPlan(t.Context(), plan, false); err == nil || !strings.Contains(err.Error(), "would recalculate") {
		t.Fatal("unsupported combined plan was accepted", err)
	}
	if _, err := reconcile.Prepare(t.Context(), client, []planmodel.Operation{
		{Type: "event", Ref: event.Str("handle"), Input: resource.Object{"type": "Residence"}, EventLinks: []planmodel.EventLinkInput{{To: "person:" + first.Str("handle"), Input: resource.Object{"role": "Primary"}}, {To: "person:" + second.Str("handle"), Input: resource.Object{"role": "Primary"}}}},
		{Type: "person", Ref: first.Str("handle"), Input: resource.Object{"primary_name": map[string]any{"first_name": "Unsupported combined correction"}}},
	}); err == nil || !strings.Contains(err.Error(), "would recalculate") {
		t.Fatal("unsupported saved plan was accepted", err)
	}
	observer.mu.Lock()
	writes := observer.writes
	observer.mu.Unlock()
	if writes != 0 || s.stored(t, resource.Events, event.Str("handle")).Str("type") != "Birth" {
		t.Fatal("combined refusal changed the event", writes)
	}
	for _, person := range before {
		if !reflect.DeepEqual(person, s.stored(t, resource.People, person.Str("handle"))) {
			t.Fatal("combined refusal changed a person")
		}
	}
	// A separately reviewed attachment can retain the event-only edit's unset indexes and reference metadata.
	observer.reset()
	residence := observed.command(t, "", "events", "edit", event.Str("handle"), "--type", "Residence", "--result", "diff")
	assertNativeMutationEffects(t, residence, "updated", want, observer)
	for _, person := range before {
		assertMutationIndexDiff(t, residence, person.Str("handle"), "birth_ref_index", "0", "-1")
	}
	observer.reset()
	attached := applyNativeLinkedEventMutation(t, observed, event.Str("handle"), "Residence", []planmodel.EventLinkInput{{To: "person:" + first.Str("handle"), Input: resource.Object{"role": "Witness"}}, {To: "person:" + second.Str("handle"), Input: resource.Object{"role": "Witness"}}})
	assertNativeMutationEffects(t, attached, "updated", map[string]string{"person/" + first.Str("handle"): "updated", "person/" + second.Str("handle"): "updated"}, observer, 2)
	for _, person := range before {
		after := s.stored(t, resource.People, person.Str("handle"))
		refs := resource.List(after["event_ref_list"])
		if after.Str("birth_ref_index") != "-1" || after.Str("death_ref_index") != "-1" || len(refs) != len(resource.List(person["event_ref_list"]))+1 || refs[len(refs)-1].Str("ref") != event.Str("handle") || refs[len(refs)-1].Str("role") != "Witness" {
			t.Fatal("native index rebasing lost the requested Witness attachment", after)
		}
		if !reflect.DeepEqual(refs[:len(refs)-1], resource.List(person["event_ref_list"])) {
			t.Fatal("compound event edit changed retained references or their evidence", person, after)
		}
		assertMutationPreservedFields(t, person, after, "birth_ref_index", "death_ref_index", "event_ref_list")
	}
	before = []resource.Object{s.stored(t, resource.People, first.Str("handle")), s.stored(t, resource.People, second.Str("handle"))}
	observer.reset()
	death := applyNativeLinkedEventMutation(t, observed, event.Str("handle"), "Death", []planmodel.EventLinkInput{{To: "person:" + first.Str("handle"), Input: resource.Object{"role": "Primary"}, Primary: "death"}, {To: "person:" + second.Str("handle"), Input: resource.Object{"role": "Primary"}, Primary: "death"}})
	assertNativeMutationEffects(t, death, "updated", want, observer, 3)
	for _, person := range before {
		after := s.stored(t, resource.People, person.Str("handle"))
		if after.Str("birth_ref_index") != "-1" || after.Str("death_ref_index") != "0" || !reflect.DeepEqual(person["event_ref_list"], after["event_ref_list"]) {
			t.Fatal("native index rebasing lost the explicit primary death selection or references", after)
		}
		assertMutationIndexDiff(t, death, person.Str("handle"), "death_ref_index", "-1", "0")
		assertMutationPreservedFields(t, person, after, "birth_ref_index", "death_ref_index")
	}
}

func checkNativeSavedEventGuardRecovery(t *testing.T, s, observed session, observer *nativeMutationObserver) {
	t.Helper()
	first := s.written(t, "", "people", "create", "--given", "Saved event subject", "--attribute", "Occupation=Carpenter")
	second := s.written(t, "", "people", "create", "--given", "Guarded event subject")
	// The first person's earlier death permits the pending name PUT; the second person's native death change must rebase its read guard.
	s.command(t, "", "events", "create", "--type", "Death", "--date", "1850", "--to", "person:"+first.Str("handle"), "--primary", "death")
	event := s.written(t, "", "events", "create", "--type", "Death", "--date", "1860", "--to", "person:"+first.Str("handle"))
	s.command(t, "", "events", "attach", event.Str("handle"), "--to", "person:"+second.Str("handle"), "--primary", "death")
	firstBefore, secondBefore := s.stored(t, resource.People, first.Str("handle")), s.stored(t, resource.People, second.Str("handle"))
	operations := []planmodel.Operation{
		{Type: "event", Ref: event.Str("handle"), Input: resource.Object{"type": "Residence"}, EventLinks: []planmodel.EventLinkInput{{To: "person:" + first.Str("handle"), Input: resource.Object{"role": "Primary"}}, {To: "person:" + second.Str("handle"), Input: resource.Object{"role": "Primary"}}}},
		{Type: "person", Ref: first.Str("handle"), Input: resource.Object{"primary_name": map[string]any{"first_name": "Saved name correction"}}},
	}
	body, err := resource.Encode(resource.Object{"operations": operations})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "event-plan.json")
	observed.command(t, string(body), "reconcile", "prepare", "--input", "@-", "--output", path)
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil || len(plan.Steps) != 2 || plan.Steps[0].Type != resource.Events || plan.Steps[1].Type != resource.People {
		t.Fatal("saved fixture did not order the event before the planned person update", plan, err)
	}
	observer.reset()
	observer.mu.Lock()
	observer.rejectNextPUT = "/api/people/" + first.Str("handle")
	observer.mu.Unlock()
	var output, diagnostic bytes.Buffer
	args := append(slices.Clone(observed.base), "reconcile", "apply", path, "--batch-size", "1", "--error-format", "json")
	if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{In: strings.NewReader(""), Out: &output, Err: &diagnostic}, s.env); err == nil {
		t.Fatal("injected rejection did not interrupt the saved person update")
	}
	assertSavedEventFailureReceipt(t, output.Bytes(), diagnostic.String(), second.Str("handle"))
	plan, err = reconcile.Load(t.Context(), path)
	if err != nil || plan.Completed != 1 || len(plan.NativeEffects) != 2 || plan.Pending != nil || plan.Steps[1].Before.Str("death_ref_index") != "0" || plan.Steps[1].After.Str("death_ref_index") != "0" || plan.Steps[1].After.Obj("primary_name").Str("first_name") != "Saved name correction" {
		t.Fatal("saved progress did not retain native effects and the pending edit", plan, err)
	}
	guarded := false
	for _, guard := range plan.Guards {
		if guard.Type == resource.People && guard.Record.Str("handle") == second.Str("handle") {
			guarded = guard.Record.Str("death_ref_index") == "-1"
		}
	}
	if !guarded {
		t.Fatal("native effect was not reflected in the existing person guard", plan.Guards)
	}
	if check := observed.command(t, "", "reconcile", "check", path); check["ready"] != true {
		t.Fatal("own native effects invalidated saved plan recovery", check)
	}
	observer.reset()
	// Reconcile saves a rendered snapshot of each written record.
	observer.snapshots = true
	resumed := observed.command(t, "", "reconcile", "apply", path, "--batch-size", "1", "--result", "diff")
	assertNativeMutationEffects(t, resumed, "updated", map[string]string{"person/" + first.Str("handle"): "updated"}, observer)
	firstAfter, secondAfter := s.stored(t, resource.People, first.Str("handle")), s.stored(t, resource.People, second.Str("handle"))
	if resumed.Obj("result").Str("completed") != "2" || firstAfter.Obj("primary_name").Str("first_name") != "Saved name correction" || firstAfter.Str("death_ref_index") != "0" || secondAfter.Str("death_ref_index") != "-1" {
		t.Fatal("saved resume omitted the name correction or native indices", resumed, firstAfter, secondAfter)
	}
	assertMutationPreservedFields(t, firstBefore, firstAfter, "primary_name")
	assertMutationPreservedFields(t, secondBefore, secondAfter, "death_ref_index")
	observer.reset()
	if repeated := observed.command(t, "", "reconcile", "apply", path); repeated.Str("outcome") != "unchanged" {
		t.Fatal("completed saved plan did not resume as a no-op", repeated)
	}
	observer.mu.Lock()
	writes := observer.writes
	observer.mu.Unlock()
	if writes != 0 {
		t.Fatal("completed saved plan redispatched native writes", writes)
	}
}

func checkNativeFamilyMutationEffects(t *testing.T, s, observed session, observer *nativeMutationObserver) {
	t.Helper()
	father := s.written(t, "", "people", "create", "--given", "Original father", "--attribute", "Occupation=Farmer")
	mother := s.written(t, "", "people", "create", "--given", "Retained mother")
	child := s.written(t, "", "people", "create", "--given", "Original child")
	newFather := s.written(t, "", "people", "create", "--given", "Replacement father")
	newChild := s.written(t, "", "people", "create", "--given", "Replacement child")
	source := s.written(t, "", "sources", "create", "--title", "Family evidence")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "5")
	note := s.written(t, "", "notes", "create", "--text", "Relationship evidence")
	before := map[string]resource.Object{}
	for _, person := range []resource.Object{father, mother, child, newFather, newChild} {
		before[person.Str("handle")] = s.stored(t, resource.People, person.Str("handle"))
	}
	observer.reset()
	create := []string{"families", "create", "--father", father.Str("handle"), "--mother", mother.Str("handle"), "--child", child.Str("handle"), "--father-relation", "Adopted", "--mother-relation", "Stepchild", "--child-citation", citation.Str("handle"), "--child-note", note.Str("handle"), "--relationship", "Unmarried", "--result", "diff"}
	assertNativeFamilyLimitRefused(t, observed, observer, 3, create...)
	family := observed.command(t, "", append(create, "--max-record-changes", "4")...)
	handle := family.Obj("result").Str("handle")
	assertNativeMutationEffects(t, family, "created", map[string]string{"family/" + handle: "created", "person/" + father.Str("handle"): "updated", "person/" + mother.Str("handle"): "updated", "person/" + child.Str("handle"): "updated"}, observer)
	for _, person := range []resource.Object{father, mother, child} {
		list := "family_list"
		if person.Str("handle") == child.Str("handle") {
			list = "parent_family_list"
		}
		after := s.stored(t, resource.People, person.Str("handle"))
		if !slices.Contains(resource.HandleValues(after, list), handle) {
			t.Fatal("family creation lost reciprocal membership", after)
		}
		assertMutationPreservedFields(t, before[person.Str("handle")], after, list)
	}
	familyBeforeParents := s.stored(t, resource.Families, handle)
	motherBefore := s.stored(t, resource.People, mother.Str("handle"))
	observer.reset()
	parentArgs := []string{"families", "set-parent", handle, "--father", newFather.Str("handle"), "--result", "diff"}
	assertNativeFamilyLimitRefused(t, observed, observer, 2, parentArgs...)
	parents := observed.command(t, "", append(parentArgs, "--max-record-changes", "3")...)
	assertNativeMutationEffects(t, parents, "updated", map[string]string{"family/" + handle: "updated", "person/" + father.Str("handle"): "updated", "person/" + newFather.Str("handle"): "updated"}, observer)
	familyBeforeChild := s.stored(t, resource.Families, handle)
	if familyBeforeChild.Str("father_handle") != newFather.Str("handle") || slices.Contains(resource.HandleValues(s.stored(t, resource.People, father.Str("handle")), "family_list"), handle) || !slices.Contains(resource.HandleValues(s.stored(t, resource.People, newFather.Str("handle")), "family_list"), handle) {
		t.Fatal("parent replacement lost native reciprocal membership", familyBeforeChild)
	}
	assertMutationPreservedFields(t, familyBeforeParents, familyBeforeChild, "father_handle")
	if !reflect.DeepEqual(motherBefore, s.stored(t, resource.People, mother.Str("handle"))) {
		t.Fatal("parent replacement changed the retained mother")
	}
	observer.reset()
	patch := fmt.Sprintf(`{"ref":%q,"frel":"Birth","private":true}`, newChild.Str("handle"))
	childArgs := []string{"families", "replace-child", handle, child.Str("handle"), "--input", patch, "--result", "diff"}
	assertNativeFamilyLimitRefused(t, observed, observer, 2, childArgs...)
	children := observed.command(t, "", append(childArgs, "--max-record-changes", "3")...)
	assertNativeMutationEffects(t, children, "updated", map[string]string{"family/" + handle: "updated", "person/" + child.Str("handle"): "updated", "person/" + newChild.Str("handle"): "updated"}, observer)
	familyAfter := s.stored(t, resource.Families, handle)
	refs := resource.List(familyAfter["child_ref_list"])
	if len(refs) != 1 || refs[0].Str("ref") != newChild.Str("handle") || refs[0].Str("frel") != "Birth" || refs[0].Str("mrel") != "Stepchild" || refs[0]["private"] != true || !slices.Equal(resource.HandleValues(refs[0], "citation_list"), []string{citation.Str("handle")}) || !slices.Equal(resource.HandleValues(refs[0], "note_list"), []string{note.Str("handle")}) {
		t.Fatal("child replacement lost relationship evidence", familyAfter)
	}
	if slices.Contains(resource.HandleValues(s.stored(t, resource.People, child.Str("handle")), "parent_family_list"), handle) || !slices.Contains(resource.HandleValues(s.stored(t, resource.People, newChild.Str("handle")), "parent_family_list"), handle) {
		t.Fatal("child replacement lost reciprocal person membership")
	}
	assertMutationPreservedFields(t, familyBeforeChild, familyAfter, "child_ref_list")
	for _, person := range []resource.Object{father, mother, child, newFather, newChild} {
		list := "family_list"
		if person.Str("handle") == child.Str("handle") || person.Str("handle") == newChild.Str("handle") {
			list = "parent_family_list"
		}
		assertMutationPreservedFields(t, before[person.Str("handle")], s.stored(t, resource.People, person.Str("handle")), list)
	}
}

func assertNativeFamilyLimitRefused(t *testing.T, s session, observer *nativeMutationObserver, limit int, args ...string) {
	t.Helper()
	observer.reset()
	var output, diagnostic bytes.Buffer
	command := append(slices.Clone(s.base), args...)
	command = append(command, "--max-record-changes", strconv.Itoa(limit))
	err := cli.Run(t.Context(), "contract-test", command, cli.Streams{In: strings.NewReader(""), Out: &output, Err: &diagnostic}, s.env)
	if err == nil || !strings.Contains(err.Error(), "--max-record-changes") {
		t.Fatal("native family write was not refused by its cap", output.String(), diagnostic.String(), err)
	}
	observer.mu.Lock()
	writes := observer.writes
	observer.mu.Unlock()
	if writes != 0 {
		t.Fatal("oversized family operation dispatched a native write", writes)
	}
	observer.reset()
}

// The proxy records native receipts and any later CLI reads of the affected
// records without changing the server, response bodies or database. The CLI
// trusts the transaction a typed write returns, so a single write must not
// read its affected records back.
type nativeMutationObserver struct {
	mu                     sync.Mutex
	effects                map[string]string
	paths                  map[string]string
	read                   map[string]bool
	writes                 int
	snapshots              bool
	rejectNextPUT          string
	loseNextNativeResponse bool
}

func (o *nativeMutationObserver) reset() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.effects, o.paths, o.read = map[string]string{}, map[string]string{}, map[string]bool{}
	o.writes = 0
	o.snapshots = false
	o.rejectNextPUT = ""
	o.loseNextNativeResponse = false
}

func observeNativeMutationEffects(t *testing.T, original session) (session, *nativeMutationObserver) {
	t.Helper()
	observer := &nativeMutationObserver{}
	observer.reset()
	target, err := url.Parse(original.base[1])
	if err != nil {
		t.Fatal(err)
	}
	reverse := httputil.NewSingleHostReverseProxy(target)
	reverse.ModifyResponse = observer.observeResponse
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observer.mu.Lock()
		reject := r.Method == "PUT" && r.URL.Path == observer.rejectNextPUT
		if reject {
			observer.rejectNextPUT = ""
		}
		if r.Method == "GET" {
			for _, handle := range strings.Split(r.URL.Query().Get("handles"), ",") {
				if key := observer.paths[strings.TrimSuffix(r.URL.Path, "/")+"/"+handle]; key != "" {
					observer.read[key] = true
				}
			}
			if key := observer.paths[r.URL.Path]; key != "" {
				observer.read[key] = true
			}
		}
		observer.mu.Unlock()
		if reject {
			http.Error(w, "contract test rejects the pending person update before dispatch", http.StatusBadRequest)
			return
		}
		reverse.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	s := original
	s.base = slices.Clone(original.base)
	s.base[1] = proxy.URL
	cfg, err := config.Load(t.Context(), original.base[3])
	if err != nil {
		t.Fatal(err)
	}
	cfg.URL = proxy.URL + "/api/"
	s.base[3] = filepath.Join(t.TempDir(), "observed-session.json")
	if err := config.Save(s.base[3], cfg); err != nil {
		t.Fatal(err)
	}
	return s, observer
}

// Existing event edits with attachments are exposed by the shared planner and
// saved reconciliation operations; ordinary `events edit` has no link flags.
func applyNativeLinkedEventMutation(t *testing.T, s session, handle, eventType string, links write.EventLinks) resource.Object {
	t.Helper()
	writer := s.connect(t, s.base[1], 5*time.Second)
	client := writer.Client()
	mutation, err := (write.MutationInput{Kind: resource.Events, Ref: handle, Input: resource.Object{"type": eventType}}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := mutation.PlanEvent(t.Context(), resource.NewLookup(client), links)
	if err != nil {
		t.Fatal(err)
	}
	result, err := testWriteRuntime(t, writer).ApplyMutationPlan(t.Context(), plan, false)
	if err != nil {
		t.Fatal(err)
	}
	complete := result.Diff != nil
	if result.Outcome.DiffComplete != nil {
		complete = *result.Outcome.DiffComplete
	}
	outcome := result.Outcome
	outcome.DiffComplete = &complete
	body, err := resource.Encode(struct {
		planmodel.Outcome
		Diff []planmodel.RecordDiff `json:"diff"`
	}{outcome, result.Diff})
	if err != nil {
		t.Fatal(err)
	}
	var decoded resource.Object
	if err := jsoninput.Decode(body, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func assertNativeMutationEffects(t *testing.T, result resource.Object, outcome string, want map[string]string, observer *nativeMutationObserver, writes ...int) {
	t.Helper()
	if result.Str("outcome") != outcome || result["verified"] != true || result["diff_complete"] != true {
		t.Fatal("native effects were not verified with a complete diff", result)
	}
	affected, diffs := resource.List(result["affected"]), resource.List(result["diff"])
	if len(affected) != len(want) || len(diffs) != len(want) {
		t.Fatal("native effects were omitted or duplicated", want, result)
	}
	for _, rows := range [][]resource.Object{affected, diffs} {
		seen := map[string]bool{}
		for _, row := range rows {
			key := row.Str("type") + "/" + row.Str("handle")
			action := row.Str("outcome")
			if action == "" {
				action = row.Str("action")
			} else if row["verified"] != true {
				t.Fatal("trusted native effect was not reported as stored", row)
			}
			if seen[key] || want[key] == "" || want[key] != action {
				t.Fatal("wrong or repeated native effect", row, want)
			}
			seen[key] = true
		}
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	wantWrites := 1
	if len(writes) > 0 {
		wantWrites = writes[0]
	}
	if observer.writes != wantWrites || !reflect.DeepEqual(observer.effects, want) {
		t.Fatal("fixture did not produce exactly the expected native transaction", observer.writes, observer.effects, want)
	}
	// Later writes in a plan may read earlier effects as their guards.
	for key := range want {
		if wantWrites == 1 && !observer.snapshots && observer.read[key] {
			t.Fatal("CLI read back a record its native transaction already reported", key)
		}
	}
}

func assertMutationIndexDiff(t *testing.T, result resource.Object, handle, field, from, to string) {
	t.Helper()
	for _, diff := range resource.List(result["diff"]) {
		if diff.Str("type") != "person" || diff.Str("handle") != handle {
			continue
		}
		for _, change := range resource.List(diff["changes"]) {
			if change.Str("field") == field && change.Str("from") == from && change.Str("to") == to {
				return
			}
		}
	}
	t.Fatal("native person index change missing from complete diff", handle, field, from, to, result)
}

func assertMutationPreservedFields(t *testing.T, before, after resource.Object, changed ...string) {
	t.Helper()
	old, err := resource.Clone(before)
	if err != nil {
		t.Fatal(err)
	}
	current, err := resource.Clone(after)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range append(slices.Clone(changed), "change") {
		delete(old, field)
		delete(current, field)
	}
	if !reflect.DeepEqual(old, current) {
		t.Fatal("native mutation changed unrelated fields", old, current)
	}
}

func assertSavedEventFailureReceipt(t *testing.T, output []byte, diagnostic, person string) {
	t.Helper()
	var failure resource.Object
	if err := jsoninput.Decode(output, &failure); err != nil || failure.Str("outcome") != "partial" || len(resource.List(failure["affected"])) != 2 {
		t.Fatal("saved failure omitted the verified native event effects", string(output), diagnostic, err)
	}
	if failure["diff_complete"] != true || failure["verified"] != false || failure.Obj("details").Str("completed") != "1" || len(resource.List(failure["diff"])) != 2 {
		t.Fatal("saved failure omitted complete native diffs or the completed prefix", failure)
	}
	for _, diff := range resource.List(failure["diff"]) {
		if diff["uncertain"] != nil {
			t.Fatal("saved failure marked a trusted native diff uncertain", diff)
		}
	}
	assertMutationIndexDiff(t, failure, person, "death_ref_index", "0", "-1")
}

func (o *nativeMutationObserver) observeResponse(response *http.Response) error {
	if response.Request.Method != "POST" && response.Request.Method != "PUT" && response.Request.Method != "DELETE" || response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if err := response.Body.Close(); err != nil {
		return err
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	decoded := body
	if response.Header.Get("Content-Encoding") == "gzip" {
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return err
		}
		decoded, err = io.ReadAll(reader)
		closeErr := reader.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	var rows []resource.Object
	if err := jsoninput.DecodeStrict(decoded, &rows); err != nil {
		return fmt.Errorf("native mutation did not return transaction rows: %w", err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.writes++
	for _, row := range rows {
		record := row.Obj("new")
		if record == nil {
			record = row.Obj("old")
		}
		kind, ok := resource.Find(strings.ToLower(row.Str("_class")))
		if !ok || record.Str("handle") == "" {
			return fmt.Errorf("native mutation returned an invalid class or identity: %v", row)
		}
		key := kind.Singular + "/" + record.Str("handle")
		o.effects[key] = map[string]string{"add": "created", "update": "updated", "delete": "deleted"}[row.Str("type")]
		o.paths["/api/"+kind.Name+"/"+record.Str("handle")] = key
		o.read[key] = false
	}
	if o.loseNextNativeResponse && response.Request.Method == "PUT" && strings.HasPrefix(response.Request.URL.Path, "/api/people/") {
		o.loseNextNativeResponse = false
		body := []byte(`{"message":"contract test lost committed native response"}`)
		response.StatusCode = http.StatusInternalServerError
		response.Status = "500 Internal Server Error"
		response.Body = io.NopCloser(bytes.NewReader(body))
		response.ContentLength = int64(len(body))
		response.Header.Del("Content-Encoding")
		response.Header.Set("Content-Length", fmt.Sprint(len(body)))
	}
	return nil
}
