package contract_test

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// Typed creation accepts stored selections directly, unlike person PUT; this models imported choices without raw transactions.
func nativeMergePersonFixture(t *testing.T, s session, refs []any, birth, death int) resource.Object {
	t.Helper()
	step, err := write.Create(resource.People, resource.Object{"primary_name": map[string]any{"first_name": "Merge subject"}, "event_ref_list": refs, "birth_ref_index": birth, "death_ref_index": death})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testWriteRuntime(t, s.writer).Execute(t.Context(), []write.Step{step}); err != nil {
		t.Fatal(err)
	}
	current := s.stored(t, resource.People, step.After.Str("handle"))
	if current.Str("birth_ref_index") != strconv.Itoa(birth) || current.Str("death_ref_index") != strconv.Itoa(death) {
		t.Fatal("typed constructor changed selected indexes", current)
	}
	return current
}

// nativeMerge merges second into first and returns the stored survivor and
// the merge's preview, whose record_changes must count exactly the records
// its transaction commits.
func nativeMerge(t *testing.T, s session, kind resource.Type, first, second string, accepted ...string) (resource.Object, resource.Object) {
	t.Helper()
	preview := s.command(t, "", kind.Name, "merge", first, second, "--dry-run")
	args := []string{kind.Name, "merge", first, second, "--expect", preview.Str("review_hash")}
	for _, field := range accepted {
		args = append(args, "--accept-discard", field)
	}
	result := s.command(t, "", args...)
	if result.Str("outcome") != "merged" || result["verified"] != true {
		t.Fatal("merge not verified", result)
	}
	if _, err := resource.Stored(t.Context(), s.client, kind, second); !resource.IsNotFound(err) {
		t.Fatal("removed candidate still exists", err)
	}
	if committed := newestTransactionRecords(t, s); preview.Str("record_changes") != strconv.Itoa(committed) {
		t.Fatal("merge preview counted", preview["record_changes"], "records, but its transaction committed", committed, preview["incoming"])
	}
	merged := s.stored(t, kind, first)
	for _, change := range resource.List(preview["changed"]) {
		if fmt.Sprint(merged[change.Str("field")]) != fmt.Sprint(change["to"]) {
			t.Fatal("predicted survivor value differs from the stored one", change, merged)
		}
	}
	return merged, preview
}

// newestTransactionRecords counts the distinct records the newest
// transaction in history commits, leaving out reference map entries.
func newestTransactionRecords(t *testing.T, s session) int {
	t.Helper()
	rows, err := resource.ReadJSON[[]resource.Object](t.Context(), s.client, "transactions/history/", url.Values{"sort": {"-id"}, "page": {"1"}, "pagesize": {"1"}}, "invalid transaction history")
	if err != nil || len(rows) != 1 {
		t.Fatal("cannot read the newest transaction", rows, err)
	}
	records := map[string]bool{}
	for _, change := range resource.List(rows[0]["changes"]) {
		if class := change.Str("obj_class"); slices.ContainsFunc(resource.Types, func(kind resource.Type) bool { return resource.Class(kind) == class }) {
			records[class+"/"+change.Str("obj_handle")] = true
		}
	}
	return len(records)
}

func TestNativeMergeContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	t.Run("source with citation and styled note backlinks", func(t *testing.T) {
		first := s.written(t, "", "sources", "create", "--set", "title=Register")
		second := s.written(t, "", "sources", "create", "--set", "title=Other register")
		citation := s.written(t, "", "citations", "create", "--source", second.Str("handle"), "--set", "page=42")
		note := s.written(t, "", "notes", "create", "--text", "entry", "--style", "link=0:5=gramps://Source/handle/"+second.Str("handle"))
		nativeMerge(t, s, resource.Sources, first.Str("handle"), second.Str("handle"), "title")
		if s.stored(t, resource.Citations, citation.Str("handle")).Str("source_handle") != first.Str("handle") {
			t.Fatal("source locator not redirected")
		}
		styles := resource.List(s.stored(t, resource.Notes, note.Str("handle")).Obj("text")["tags"])
		if styles[0].Str("value") != "gramps://Source/handle/"+first.Str("handle") {
			t.Fatal("styled handle link not redirected")
		}
	})
	t.Run("person names evidence and separate families", func(t *testing.T) {
		first := s.written(t, "", "people", "create", "--given", "Maria")
		second := s.written(t, "", "people", "create", "--given", "Mary")
		spouse := s.written(t, "", "people", "create", "--given", "Spouse")
		child := s.written(t, "", "people", "create", "--given", "Child")
		family1 := s.written(t, "", "families", "create", "--father", first.Str("handle"), "--mother", spouse.Str("handle"))
		family2 := s.written(t, "", "families", "create", "--father", second.Str("handle"), "--mother", spouse.Str("handle"), "--child", child.Str("handle"))
		s.command(t, "", "notes", "create", "--text", "Evidence", "--to", "person:"+second.Str("handle"))
		merged, preview := nativeMerge(t, s, resource.People, first.Str("handle"), second.Str("handle"))
		if len(resource.List(merged["alternate_names"])) == 0 || len(resource.HandleValues(merged, "family_list")) != 2 {
			t.Fatal("names or families lost", merged)
		}
		attribute := preview.Obj("carried").Obj("attribute")
		if attribute.Str("value") != second.Str("gramps_id") || resource.AttributeValue(merged, attribute.Str("type")) != second.Str("gramps_id") {
			t.Fatal("predicted Merged Gramps ID attribute differs from the stored one", attribute, merged["attribute_list"])
		}
		// The family merge also commits both chosen parents.
		nativeMerge(t, s, resource.Families, family1.Str("handle"), family2.Str("handle"))
		checkNativePersonMergeNames(t, s, preview, merged)
	})
	t.Run("person selected birth and death references", func(t *testing.T) {
		checkNativeMergeVitalSelections(t, s)
	})
	t.Run("families with missing parents", func(t *testing.T) {
		parent := s.written(t, "", "people", "create", "--given", "Single parent")
		first := s.written(t, "", "families", "create", "--father", parent.Str("handle"))
		second := s.written(t, "", "families", "create", "--mother", parent.Str("handle"))
		// Two absent parents also exercise the native empty-handle arguments.
		empty := s.written(t, "", "families", "create", "--relationship", "Married")
		if _, preview := nativeMerge(t, s, resource.Families, first.Str("handle"), empty.Str("handle")); fmt.Sprint(preview["changed"]) != "[map[field:type from:Unknown to:Married]]" {
			t.Fatal("family merge preview did not predict that an Unknown survivor takes the other's type", preview["changed"])
		}
		empty = s.written(t, "", "families", "create")
		nativeMerge(t, s, resource.Families, empty.Str("handle"), second.Str("handle"))
	})
	t.Run("event and citation reference evidence", func(t *testing.T) {
		person := s.written(t, "", "people", "create", "--given", "Event subject")
		first := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1880")
		second := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1881", "--to", "person:"+person.Str("handle"), "--primary", "birth")
		nativeMerge(t, s, resource.Events, first.Str("handle"), second.Str("handle"), "date")
		source := s.written(t, "", "sources", "create", "--set", "title=Book")
		c1 := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--set", "page=42", "--set", "confidence=2")
		c2 := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--set", "page=42", "--set", "confidence=4", "--set", "private=true", "--to", "person:"+person.Str("handle"))
		if _, preview := nativeMerge(t, s, resource.Citations, c1.Str("handle"), c2.Str("handle")); len(resource.List(preview["changed"])) != 2 {
			t.Fatal("citation merge preview did not predict the confidence and privacy the survivor takes", preview["changed"])
		}
	})
	t.Run("duplicate event removal renumbers incoming vital selections", func(t *testing.T) {
		checkNativeEventRemovalRenumbering(t, s)
	})
	t.Run("event merge reselects a collapsed vital selection", func(t *testing.T) {
		checkNativeEventMergeReselection(t, s)
	})
	t.Run("notes repositories and places", func(t *testing.T) {
		for _, kind := range []resource.Type{resource.Notes, resource.Repositories, resource.Places} {
			var first, second resource.Object
			switch kind {
			case resource.Notes:
				first = s.written(t, "", kind.Name, "create", "--text", "Same")
				second = s.written(t, "", kind.Name, "create", "--text", "Same")
			case resource.Repositories:
				first = s.written(t, "", kind.Name, "create", "--set", "name=Archive")
				second = s.written(t, "", kind.Name, "create", "--set", "name=Archive")
			case resource.Places:
				first = s.written(t, "", kind.Name, "create", "--set", "title=Town", "--set", "name.value=Town")
				second = s.written(t, "", kind.Name, "create", "--set", "title=Town", "--set", "name.value=Historical Town")
				// Events of both places; the merge commits only those of the removed one.
				for _, place := range []resource.Object{first, second, second} {
					s.written(t, "", "events", "create", "--type", "Residence", "--date", "1880", "--place", place.Str("handle"))
				}
			}
			merged, preview := nativeMerge(t, s, kind, first.Str("handle"), second.Str("handle"))
			if name := preview.Obj("carried").Str("alternate_name"); kind == resource.Places && (preview.Str("record_changes") != "4" || !slices.ContainsFunc(resource.List(merged["alt_names"]), func(alt resource.Object) bool { return alt.Str("value") == name && name != "" })) {
				t.Fatal("place merge preview differs from the stored merge", preview, merged["alt_names"])
			}
		}
	})
	t.Run("identical media originals", func(t *testing.T) {
		checkNativeMergeMediaOriginals(t, s)
	})
}

func checkNativeEventRemovalRenumbering(t *testing.T, s session) {
	t.Helper()
	for _, selectedBirth := range []int{0, 1} {
		birth := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1858-09-23")
		duplicate := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1858-09-23")
		death := s.written(t, "", "events", "create", "--type", "Death", "--date", "1884-03-01")
		note := s.written(t, "", "notes", "create", "--text", "Reference evidence")
		ref := func(event resource.Object) map[string]any {
			return map[string]any{"ref": event.Str("handle"), "role": "Primary", "private": true, "note_list": []any{note.Str("handle")}}
		}
		person := nativeMergePersonFixture(t, s, []any{ref(birth), ref(duplicate), ref(death)}, selectedBirth, 2)
		_, preview := nativeMerge(t, s, resource.Events, birth.Str("handle"), duplicate.Str("handle"))
		current := s.stored(t, resource.People, person.Str("handle"))
		predicted := map[string]string{"birth_ref_index": strconv.Itoa(selectedBirth), "death_ref_index": "2"}
		for _, shift := range resource.List(preview["vital_shifts"]) {
			predicted[shift.Str("field")] = shift.Str("to")
		}
		if predicted["birth_ref_index"] != current.Str("birth_ref_index") || predicted["death_ref_index"] != current.Str("death_ref_index") {
			t.Fatal("predicted vital indexes differ from the stored ones", preview["vital_shifts"], current)
		}
		wantRefs := resource.List(person["event_ref_list"])
		if current.Str("birth_ref_index") != "0" || current.Str("death_ref_index") != "1" || !reflect.DeepEqual(current["event_ref_list"], []any{map[string]any(wantRefs[0]), map[string]any(wantRefs[2])}) {
			t.Fatal("event merge changed selected handles, reference order or metadata", current)
		}
	}
}

func checkNativeMergeVitalSelections(t *testing.T, s session) {
	t.Helper()
	birth := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1856-04-20")
	death := s.written(t, "", "events", "create", "--type", "Death", "--date", "1910-04-20")
	oldBirth := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1800-04-20")
	oldDeath := s.written(t, "", "events", "create", "--type", "Death", "--date", "1899-04-20")
	residence := s.written(t, "", "events", "create", "--type", "Residence", "--date", "1880")
	source := s.written(t, "", "sources", "create", "--title", "Vital reference evidence")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "23")
	note := s.written(t, "", "notes", "create", "--text", "Selected reference evidence")
	primary := func(event resource.Object) map[string]any {
		return map[string]any{"ref": event.Str("handle"), "role": "Primary", "private": true, "note_list": []any{note.Str("handle")}, "attribute_list": []any{map[string]any{"type": "Detail", "value": "Original reference evidence", "citation_list": []any{citation.Str("handle")}}}}
	}
	ordinary := func(event resource.Object) map[string]any {
		return map[string]any{"ref": event.Str("handle"), "role": "Primary"}
	}
	witness := map[string]any{"ref": birth.Str("handle"), "role": "Witness"}
	for _, test := range []struct {
		name                         string
		firstRefs, secondRefs        []any
		firstBirth, firstDeath       int
		secondBirth, secondDeath     int
		wantBirth, wantDeath         string
		wantBirthFrom, wantDeathFrom string
		wantDiscard                  []string
		blocked                      bool
	}{
		{name: "append both with witness and different source indexes", firstRefs: []any{ordinary(residence), witness}, secondRefs: []any{primary(death), primary(birth)}, firstBirth: -1, firstDeath: -1, secondBirth: 1, secondDeath: 0, wantBirth: birth.Str("handle"), wantDeath: death.Str("handle"), wantBirthFrom: "other", wantDeathFrom: "other"},
		{name: "deduplicate both already linked on unset survivor", blocked: true, firstRefs: []any{ordinary(oldBirth), primary(birth), ordinary(oldDeath), primary(death), witness}, secondRefs: []any{primary(death), primary(birth)}, firstBirth: -1, firstDeath: -1, secondBirth: 1, secondDeath: 0, wantBirth: birth.Str("handle"), wantDeath: death.Str("handle"), wantBirthFrom: "other", wantDeathFrom: "other"},
		{name: "equivalent references gain selected privacy and evidence", blocked: true, firstRefs: []any{ordinary(oldBirth), ordinary(birth), ordinary(oldDeath), ordinary(death), witness}, secondRefs: []any{primary(death), primary(birth)}, firstBirth: -1, firstDeath: -1, secondBirth: 1, secondDeath: 0, wantBirth: birth.Str("handle"), wantDeath: death.Str("handle"), wantBirthFrom: "other", wantDeathFrom: "other"},
		{name: "deduplicate birth and append death", blocked: true, firstRefs: []any{ordinary(residence), primary(birth), witness}, secondRefs: []any{primary(death), primary(birth)}, firstBirth: -1, firstDeath: -1, secondBirth: 1, secondDeath: 0, wantBirth: birth.Str("handle"), wantDeath: death.Str("handle"), wantBirthFrom: "other", wantDeathFrom: "other"},
		{name: "same selected handles at different indexes", firstRefs: []any{ordinary(residence), primary(birth), primary(death)}, secondRefs: []any{primary(death), primary(birth)}, firstBirth: 1, firstDeath: 2, secondBirth: 1, secondDeath: 0, wantBirth: birth.Str("handle"), wantDeath: death.Str("handle"), wantBirthFrom: "survivor", wantDeathFrom: "survivor"},
		{name: "different occupied selections require review", firstRefs: []any{ordinary(oldBirth), ordinary(oldDeath)}, secondRefs: []any{primary(death), primary(birth)}, firstBirth: 0, firstDeath: 1, secondBirth: 1, secondDeath: 0, wantBirth: oldBirth.Str("handle"), wantDeath: oldDeath.Str("handle"), wantBirthFrom: "survivor", wantDeathFrom: "survivor", wantDiscard: []string{"birth_ref_index", "death_ref_index"}},
		{name: "both unset keep primary references unselected", firstRefs: []any{ordinary(oldBirth)}, secondRefs: []any{primary(death), primary(birth)}, firstBirth: -1, firstDeath: -1, secondBirth: -1, secondDeath: -1, wantBirthFrom: "unset", wantDeathFrom: "unset"},
	} {
		t.Run(test.name, func(t *testing.T) {
			first := nativeMergePersonFixture(t, s, test.firstRefs, test.firstBirth, test.firstDeath)
			second := nativeMergePersonFixture(t, s, test.secondRefs, test.secondBirth, test.secondDeath)
			preview := s.command(t, "", "people", "merge", first.Str("handle"), second.Str("handle"), "--dry-run")
			vitals := resource.List(preview["vital_selections"])
			if len(vitals) != 2 || vitals[0].Str("chosen_handle") != test.wantBirth || vitals[1].Str("chosen_handle") != test.wantDeath || vitals[0].Str("chosen_from") != test.wantBirthFrom || vitals[1].Str("chosen_from") != test.wantDeathFrom || fmt.Sprint(discardedFields(preview)) != fmt.Sprint(test.wantDiscard) || preview["can_apply"] != (len(test.wantDiscard) == 0 && !test.blocked) {
				t.Fatal("vital selection review differs", preview)
			}
			if test.blocked {
				boundary, err := resource.TransactionBoundary(t.Context(), s.client)
				if err != nil {
					t.Fatal(err)
				}
				var out, diagnostic bytes.Buffer
				args := append(slices.Clone(s.base), "people", "merge", first.Str("handle"), second.Str("handle"), "--expect", preview.Str("review_hash"))
				if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{Out: &out, Err: &diagnostic}, s.env); err == nil {
					t.Fatal("unsupported merge was dispatched", out.String())
				}
				actual, err := resource.TransactionBoundary(t.Context(), s.client)
				if err != nil || actual != boundary || !reflect.DeepEqual(first, s.stored(t, resource.People, first.Str("handle"))) || !reflect.DeepEqual(second, s.stored(t, resource.People, second.Str("handle"))) {
					t.Fatal("blocked merge changed candidates", err)
				}
				return
			}
			if len(test.wantDiscard) != 0 {
				var out, diagnostics bytes.Buffer
				args := append(slices.Clone(s.base), "people", "merge", first.Str("handle"), second.Str("handle"), "--expect", preview.Str("review_hash"))
				if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{Out: &out, Err: &diagnostics}, s.env); err == nil {
					t.Fatal("conflicting vital selections merged without discard review", out.String())
				}
				if !reflect.DeepEqual(first, s.stored(t, resource.People, first.Str("handle"))) || !reflect.DeepEqual(second, s.stored(t, resource.People, second.Str("handle"))) {
					t.Fatal("rejected conflict review changed merge candidates")
				}
			}
			merged, _ := nativeMerge(t, s, resource.People, first.Str("handle"), second.Str("handle"), test.wantDiscard...)
			assertMergedNativeEventReferences(t, first, second, merged, test.wantBirth, test.wantDeath)
		})
	}
}

func discardedFields(preview resource.Object) []string {
	fields := []string{}
	for _, discard := range resource.List(preview["discarded"]) {
		fields = append(fields, discard.Str("field"))
	}
	return fields
}

// checkNativePersonMergeNames checks the predicted alternate name of a merge
// whose names differ, then that an equal name joins no alternate names.
func checkNativePersonMergeNames(t *testing.T, s session, preview, merged resource.Object) {
	t.Helper()
	stored := func(merged resource.Object) []string {
		names := []string{}
		for _, name := range resource.List(merged["alternate_names"]) {
			names = append(names, resource.NameText(name))
		}
		return names
	}
	if name := preview.Obj("carried").Str("alternate_name"); name == "" || !slices.Contains(stored(merged), name) {
		t.Fatal("predicted alternate name differs from the stored ones", name, merged["alternate_names"])
	}
	first := s.written(t, "", "people", "create", "--given", "Ada", "--surname", "Example")
	second := s.written(t, "", "people", "create", "--given", "Ada", "--surname", "Example")
	merged, preview = nativeMerge(t, s, resource.People, first.Str("handle"), second.Str("handle"))
	if name := preview.Obj("carried").Str("alternate_name"); name != "" || len(stored(merged)) != 0 {
		t.Fatal("an equal name was predicted or stored as an alternate name", name, merged["alternate_names"])
	}
}

// Core unsets a selected reference that an event merge collapses into an
// equivalent one and selects the first Primary birth, here an earlier claim.
// The CLI blocks the merge; the direct typed merge demonstrates the gap.
func checkNativeEventMergeReselection(t *testing.T, s session) {
	t.Helper()
	refs, events := []any{}, []resource.Object{}
	for _, date := range []string{"1850", "1851", "1851"} {
		event := s.written(t, "", "events", "create", "--type", "Birth", "--date", date)
		events, refs = append(events, event), append(refs, map[string]any{"ref": event.Str("handle"), "role": "Primary"})
	}
	person := nativeMergePersonFixture(t, s, refs, 2, -1)
	survivor, other := events[1].Str("handle"), events[2].Str("handle")
	preview := s.command(t, "", "events", "merge", survivor, other, "--dry-run")
	if preview["can_apply"] != false || !strings.Contains(fmt.Sprint(preview["blockers"]), "would move person") {
		t.Fatal("event merge that moves a vital selection was not blocked", preview)
	}
	var out, diagnostic bytes.Buffer
	args := append(slices.Clone(s.base), "events", "merge", survivor, other, "--expect", preview.Str("review_hash"))
	if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{Out: &out, Err: &diagnostic}, s.env); err == nil {
		t.Fatal("blocked event merge was dispatched", out.String())
	}
	s.stored(t, resource.Events, other)
	if _, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "events/" + survivor + "/merge/" + other, Body: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	current := s.stored(t, resource.People, person.Str("handle"))
	if current.Str("birth_ref_index") != "0" || len(resource.List(current["event_ref_list"])) != 2 {
		t.Fatal("pinned API no longer reselects the earlier birth; review the event merge blocker and the design.md gap", current)
	}
	if shifts := resource.List(preview["vital_shifts"]); len(shifts) != 1 || shifts[0].Str("field") != "birth_ref_index" || shifts[0].Str("to") != current.Str("birth_ref_index") {
		t.Fatal("predicted birth selection differs from the stored one", shifts, current)
	}
}

func assertMergedNativeEventReferences(t *testing.T, first, second, merged resource.Object, wantBirth, wantDeath string) {
	t.Helper()
	selected := func(field string) string {
		index, err := strconv.Atoi(merged.Str(field))
		if err != nil || index < -1 || index >= len(resource.List(merged["event_ref_list"])) {
			t.Fatal("invalid merged vital index", field, merged)
		}
		if index == -1 {
			return ""
		}
		return resource.List(merged["event_ref_list"])[index].Str("ref")
	}
	if selected("birth_ref_index") != wantBirth || selected("death_ref_index") != wantDeath {
		t.Fatal("merged selected handles differ", merged)
	}
	// Equivalent fixture references are identical or the other contributes all evidence; native merge preserves their position.
	wantRefs := slices.Clone(first["event_ref_list"].([]any))
	for _, ref := range resource.List(second["event_ref_list"]) {
		index := slices.IndexFunc(resource.List(wantRefs), func(old resource.Object) bool {
			return old.Str("ref") == ref.Str("ref") && old.Str("role") == ref.Str("role")
		})
		if index < 0 {
			wantRefs = append(wantRefs, map[string]any(ref))
		} else {
			wantRefs[index] = map[string]any(ref)
		}
	}
	if !reflect.DeepEqual(merged["event_ref_list"], wantRefs) {
		t.Fatal("merge changed event reference order, role, privacy or evidence", wantRefs, merged["event_ref_list"])
	}
}

func checkNativeMergeMediaOriginals(t *testing.T, s session) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "evidence.txt")
	if err := os.WriteFile(path, []byte("original evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	first := s.written(t, "", "media", "upload", path)
	second := s.written(t, "", "media", "upload", path)
	nativeMerge(t, s, resource.Media, first.Str("handle"), second.Str("handle"))
	if err := os.WriteFile(path, []byte("different original evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	different := s.written(t, "", "media", "upload", path)
	review := s.command(t, "", "media", "merge", first.Str("handle"), different.Str("handle"), "--dry-run")
	if review["can_apply"] != false || len(review["blockers"].([]any)) == 0 {
		t.Fatal("different media originals allowed", review)
	}
	s.stored(t, resource.Media, different.Str("handle"))
}
