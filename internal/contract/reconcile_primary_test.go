package contract_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestPrimarySelectionAndSavedRepairContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	oldBirth := s.written(t, "", "events", "create", "--type", "Birth", "--date", "between 1942 and 1943")
	death := s.written(t, "", "events", "create", "--type", "Death", "--date", "2011-03-14")
	birth := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1942-07-23")
	residence := s.written(t, "", "events", "create", "--type", "Residence", "--date", "1998")
	original := filepath.Join(t.TempDir(), "portrait.txt")
	if err := os.WriteFile(original, []byte("original evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	media := s.written(t, "", "media", "upload", original)
	initial := resource.Object{"primary_name": map[string]any{"first_name": "Legacy person"}, "event_ref_list": []any{map[string]any{"ref": oldBirth.Str("handle"), "role": "Primary", "private": true}, map[string]any{"ref": death.Str("handle"), "role": "Primary"}}}
	input, _ := resource.Encode(initial)
	person := s.written(t, string(input), "people", "create", "--input", "@-")
	baseline := s.stored(t, resource.People, person.Str("handle"))
	assertUnsetPrimaryWriteProtection(t, s, baseline)
	operations := []planmodel.Operation{{Type: "event", Ref: birth.Str("handle"), EventLinks: []planmodel.EventLinkInput{{To: "person:" + person.Str("handle"), Input: resource.Object{"role": "Primary"}, Primary: "birth"}}}, {Type: "event", Ref: death.Str("handle"), EventLinks: []planmodel.EventLinkInput{{To: "person:" + person.Str("handle"), Input: resource.Object{"role": "Primary"}, Primary: "death"}}}, {Type: "event", Ref: residence.Str("handle"), EventLinks: []planmodel.EventLinkInput{{To: "person:" + person.Str("handle"), Input: resource.Object{"role": "Primary"}}}}}
	operations = append(operations, planmodel.Operation{Type: "person", Ref: person.Str("handle"), Input: resource.Object{"attribute_list": []any{map[string]any{"type": "Ancestry ID", "value": "123:1030:456", "private": false}}}, Names: []planmodel.NameInput{{Input: resource.Object{"first_name": "Alternate person", "surname_list": []any{map[string]any{"surname": "Evidence", "primary": true}}}}}})
	operations = append(operations, planmodel.Operation{Type: "media", Ref: media.Str("handle"), To: []string{"person:" + person.Str("handle")}})
	request, _ := resource.Encode(resource.Object{"operations": operations})
	path := filepath.Join(t.TempDir(), "plan.json")
	s.command(t, string(request), "reconcile", "prepare", "--input", "@-", "--output", path)
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil || len(plan.Steps) != 1 {
		t.Fatal("person evidence was not combined", err)
	}
	// Reproduce a saved plan predating native PUT normalization, retaining every handle, event choice and original snapshot.
	legacy, err := resource.Clone(plan.Steps[0].After)
	if err != nil {
		t.Fatal(err)
	}
	legacy["event_ref_list"] = append(slices.Clone(baseline["event_ref_list"].([]any)), map[string]any{"ref": birth.Str("handle"), "role": "Primary"}, map[string]any{"ref": residence.Str("handle"), "role": "Primary"})
	legacy["birth_ref_index"], legacy["death_ref_index"] = 2, 1
	plan.Steps[0].After = legacy
	savePlan(t, path, plan)
	legacyJSON, _ := resource.Encode(legacy)
	s.command(t, "", "api", "PUT", "people/"+person.Str("handle"), "--data", string(legacyJSON))
	current := s.stored(t, resource.People, person.Str("handle"))
	if current.Str("birth_ref_index") != "0" || len(resource.List(current["event_ref_list"])) != 4 {
		t.Fatal("native PUT did not commit its first-birth normalization", current)
	}
	repairCommittedPrimaryPlan(t, s, path, person.Str("handle"), birth.Str("handle"))
	s.command(t, "", "reconcile", "check", path)
	s.command(t, "", "reconcile", "apply", path)
	current = s.stored(t, resource.People, person.Str("handle"))
	refs := resource.List(current["event_ref_list"])
	if current.Str("birth_ref_index") != "0" || current.Str("death_ref_index") != "1" || len(refs) != 4 || refs[0].Str("ref") != birth.Str("handle") || refs[1].Str("ref") != death.Str("handle") || refs[2].Str("ref") != oldBirth.Str("handle") || refs[2]["private"] != true || refs[3].Str("ref") != residence.Str("handle") {
		t.Fatal("native repair lost an alternate, selected the wrong event or discarded metadata", current)
	}
	if resource.List(current["alternate_names"])[0].Str("first_name") != "Alternate person" {
		t.Fatal("repair lost the planned alternate name", current)
	}
	if resource.List(current["media_list"])[0].Str("ref") != media.Str("handle") || resource.List(current["attribute_list"])[0].Str("value") != "123:1030:456" {
		t.Fatal("repair lost original media or source identity", current)
	}
	s.command(t, "", "reconcile", "check", path)
	if result := s.command(t, "", "reconcile", "apply", path); result.Str("outcome") != "unchanged" {
		t.Fatal("repaired plan repeated writes", result)
	}
	preferred := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1942-07-24", "--to", "person:"+person.Str("handle"), "--primary", "birth")
	current = s.stored(t, resource.People, person.Str("handle"))
	refs = resource.List(current["event_ref_list"])
	if current.Str("birth_ref_index") != "0" || refs[0].Str("ref") != preferred.Str("handle") || len(refs) != 5 || refs[3]["private"] != true {
		t.Fatal("explicit primary selection failed native PUT or discarded an alternate", current)
	}
	assertQueuedLegacyPrimaryRefusal(t, s, current, oldBirth.Str("handle"))
}

func repairCommittedPrimaryPlan(t *testing.T, s session, path, person, birth string) {
	t.Helper()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A blind resume must preserve the legacy snapshot needed to recognize and repair the committed native normalization.
	var output, diagnostic bytes.Buffer
	args := append(slices.Clone(s.base), "reconcile", "apply", path)
	if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{Out: &output, Err: &diagnostic}, s.env); err == nil {
		t.Fatal("unrepaired legacy write passed preflight")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed resume destroyed the recovery snapshot", err)
	}
	preview := s.command(t, "", "reconcile", "repair-primary", path, "--step", "1", "--dry-run")
	if preview["saved_plan_updated"] != false || preview.Obj("primary_events").Obj("birth").Str("handle") != birth {
		t.Fatal("repair changed the intended event identity", preview)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("repair preview changed the saved plan", err)
	}
	s.command(t, "", "people", "edit", person, "--given", "External edit")
	args = append(slices.Clone(s.base), "reconcile", "repair-primary", path, "--step", "1")
	if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{Out: &output, Err: &diagnostic}, s.env); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatal("repair concealed an unrelated edit", err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed repair changed the saved plan", err)
	}
	s.command(t, "", "people", "edit", person, "--given", "Legacy person")
	preRepair := s.stored(t, resource.People, person)
	repaired := s.command(t, "", "reconcile", "repair-primary", path, "--step", "1")
	if repaired["saved_plan_updated"] != true || repaired.Str("completed") != "0" {
		t.Fatal("repair wrote the tree or advanced progress", repaired)
	}
	liveAfter := s.stored(t, resource.People, person)
	beforeJSON, _ := resource.Encode(preRepair)
	afterJSON, _ := resource.Encode(liveAfter)
	if !bytes.Equal(beforeJSON, afterJSON) {
		t.Fatal("saved-plan repair changed live records")
	}
}

func assertQueuedLegacyPrimaryRefusal(t *testing.T, s session, current resource.Object, oldBirth string) {
	t.Helper()
	// Typed PUT cannot express this queued legacy choice; refusal must preserve both the live record and recovery snapshot.
	queued, err := reconcile.Prepare(t.Context(), s.client, []planmodel.Operation{{Type: "event", Ref: oldBirth, EventLinks: []planmodel.EventLinkInput{{To: "person:" + current.Str("handle"), Input: resource.Object{"role": "Primary"}, Primary: "birth"}}}})
	if err != nil {
		t.Fatal(err)
	}
	queued.Steps[0].After["event_ref_list"] = current["event_ref_list"]
	queued.Steps[0].After["birth_ref_index"] = 3
	queued.Steps[0].After["death_ref_index"] = current["death_ref_index"]
	queuedPath := filepath.Join(t.TempDir(), "queued.json")
	savePlan(t, queuedPath, queued)
	before, _ := os.ReadFile(queuedPath)
	if preview := s.command(t, "", "reconcile", "apply", queuedPath, "--dry-run"); resource.List(preview["steps"])[0].Obj("person_invariants").Str("birth_ref_index") != "3" {
		t.Fatal("queued vital preservation missing from offline preview", preview)
	}
	if after, _ := os.ReadFile(queuedPath); !bytes.Equal(before, after) {
		t.Fatal("offline preview changed queued plan")
	}
	var output, diagnostic bytes.Buffer
	args := append(slices.Clone(s.base), "reconcile", "apply", queuedPath)
	if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{Out: &output, Err: &diagnostic}, s.env); err == nil || !strings.Contains(err.Error(), "would recalculate") {
		t.Fatal("unsupported queued primary choice was dispatched", err)
	}
	liveJSON, _ := resource.Encode(s.stored(t, resource.People, current.Str("handle")))
	currentJSON, _ := resource.Encode(current)
	if !bytes.Equal(liveJSON, currentJSON) {
		t.Fatal("refused queued plan changed the live person")
	}
	if after, _ := os.ReadFile(queuedPath); !bytes.Equal(before, after) {
		t.Fatal("refused queued plan changed the recovery snapshot")
	}
}

func assertUnsetPrimaryWriteProtection(t *testing.T, s session, baseline resource.Object) {
	t.Helper()
	if baseline.Str("birth_ref_index") != "-1" {
		t.Fatal("fixture did not retain a legacy unset primary", baseline)
	}
	var rejectedOut, rejectedErr bytes.Buffer
	baselineJSON, err := resource.Encode(baseline)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"people", "edit", baseline.Str("handle"), "--gender", "male"},
		{"api", "PUT", "people/" + baseline.Str("handle"), "--data", string(baselineJSON)},
	} {
		if err := cli.Run(t.Context(), "contract-test", append(slices.Clone(s.base), args...), cli.Streams{Out: &rejectedOut, Err: &rejectedErr}, s.env); err == nil || (!strings.Contains(err.Error(), "would select it implicitly") && !strings.Contains(err.Error(), "would recalculate")) {
			t.Fatal("unrelated native update did not reject implicit vital selection", err)
		}
		current := s.stored(t, resource.People, baseline.Str("handle"))
		if current.Str("birth_ref_index") != "-1" || current.Str("death_ref_index") != "-1" || current.Str("gender") != baseline.Str("gender") {
			t.Fatal("rejected edit changed the native person", current)
		}
	}
}
