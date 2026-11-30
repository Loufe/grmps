package cli

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestLaterImportPreservesManualLinkRemovalsAndEditedEventDescription(t *testing.T) {
	t.Parallel()
	fake, base, branch, prior := comparisonImport(t, "UPDATE EventTable SET Details='Original literal source details' WHERE EventID=7;")
	old := mustImportPlan(t, prior)
	person, family := old.Results["src_person_1"].Handle, old.Results["src_family_5"].Handle
	father, event := old.Results["src_person_2"].Handle, old.Results["src_event_7"].Handle
	executeImport(t, base, "events", "detach", event, "--from", "person:"+person, "--clear-primary")
	executeImport(t, base, "families", "set-parent", family, "--father=")
	executeImport(t, base, "families", "remove-child", family, person)
	edited := fake.Record(resource.Events, event)
	edited["description"] = "Outside research supersedes the source description"
	fake.Seed(t, "events", edited)
	mapping := reviewedCorrectionMapping(t, base, branch, prior)
	repeated := filepath.Join(t.TempDir(), "repeat.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--output", repeated)
	plan := mustImportPlan(t, repeated)
	if len(plan.Steps)+len(plan.Families)+len(plan.Uploads) != 0 {
		t.Fatal("unchanged export restored manual removals or regenerated notes", plan.Steps, plan.Families)
	}
	executeImport(t, base, "reconcile", "apply", repeated)
	if len(resource.List(fake.Record(resource.People, person)["event_ref_list"])) != 0 || fake.Record(resource.Families, family).Str("father_handle") != "" || len(resource.List(fake.Record(resource.Families, family)["child_ref_list"])) != 0 {
		t.Fatal("manual removals were restored")
	}
	if len(correctionHandles(fake.Record(resource.People, person)["parent_family_list"])) != 0 || len(correctionHandles(fake.Record(resource.People, father)["family_list"])) != 0 {
		t.Fatal("removed reciprocal memberships were restored")
	}
}

func TestLaterImportPreservesManuallyReplacedParent(t *testing.T) {
	t.Parallel()
	fake, base, branch, prior := comparisonImport(t)
	family := mustImportPlan(t, prior).Results["src_family_5"].Handle
	fake.SeedJSON(t, "people", `{"handle":"researched-parent","gramps_id":"I9000","primary_name":{"first_name":"Outside research"},"family_list":[],"parent_family_list":[]}`)
	executeImport(t, base, "families", "set-parent", family, "--father", "researched-parent")
	mapping := reviewedCorrectionMapping(t, base, branch, prior)
	path := filepath.Join(t.TempDir(), "repeat.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--output", path)
	plan := mustImportPlan(t, path)
	if len(plan.Steps)+len(plan.Families)+len(plan.Uploads) != 0 || fake.Record(resource.Families, family).Str("father_handle") != "researched-parent" {
		t.Fatal("outside parent replacement was not preserved", plan)
	}
}
