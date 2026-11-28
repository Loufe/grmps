package reconcile

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestPrimaryRepairRejectsUnknownAndReferenceEditsWithoutSaving(t *testing.T) {
	for _, mode := range []string{"not written", "committed", "unknown edit", "new unknown", "reference metadata", "primary edit"} {
		t.Run(mode, func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"old","role":"Primary"},{"ref":"death","role":"Primary"}],"future":{"flags":[true,false]}}`)
			fake.SeedJSON(t, "events", `{"handle":"old","gramps_id":"E1","type":"Birth"}`)
			fake.SeedJSON(t, "events", `{"handle":"new","gramps_id":"E2","type":"Birth"}`)
			fake.SeedJSON(t, "events", `{"handle":"death","gramps_id":"E3","type":"Death"}`)
			grampsWriter := fake.Writer()
			client := grampsWriter.Client()
			operations := []planmodel.Operation{{Type: "event", Ref: "E2", EventLinks: []planmodel.EventLinkInput{{To: "person:I1", Input: resource.Object{"role": "Primary"}, Primary: "birth"}}}, {Type: "event", Ref: "E3", EventLinks: []planmodel.EventLinkInput{{To: "person:I1", Input: resource.Object{"role": "Primary"}, Primary: "death"}}}}
			plan, err := Prepare(t.Context(), client, operations)
			if err != nil {
				t.Fatal(err)
			}
			step := &plan.Steps[0]
			step.After["event_ref_list"] = []any{map[string]any{"ref": "old", "role": "Primary"}, map[string]any{"ref": "death", "role": "Primary"}, map[string]any{"ref": "new", "role": "Primary"}}
			step.After["birth_ref_index"], step.After["death_ref_index"] = 2, 1
			current, err := write.PersonWithNativeDefaults(step.After)
			if err != nil {
				t.Fatal(err)
			}
			current["birth_ref_index"] = 0
			switch mode {
			case "not written":
				current = step.Before
			case "unknown edit":
				current.Obj("future")["flags"] = []any{false, false}
			case "new unknown":
				current["future_added"] = map[string]any{"external": true}
			case "reference metadata":
				resource.List(current["event_ref_list"])[2]["private"] = true
			case "primary edit":
				current["birth_ref_index"] = 1
			}
			fake.Seed(t, "people", current)
			path := filepath.Join(t.TempDir(), "plan.json")
			if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(path)
			start := len(fake.Requests())
			lockPath := filepath.Join(t.TempDir(), "write.lock")
			plans := lockedPlans(fake, lockPath)
			result, err := RepairPrimary(t.Context(), write.NewRuntime(grampsWriter, lockPath), path, 1, false)
			if len(*plans) == 0 || slices.ContainsFunc(*plans, func(plan string) bool { return plan != path }) {
				t.Fatal("repair did not hold the write lock for its plan", *plans)
			}
			allowed := mode == "committed" || mode == "not written"
			if allowed {
				repaired, loadErr := Load(t.Context(), path)
				if err != nil || loadErr != nil || !result.SavedPlanUpdated || repaired.Completed != 0 || repaired.Steps[0].After.Str("birth_ref_index") != "0" || repaired.Steps[0].After.Obj("future")["flags"].([]any)[0] != true {
					t.Fatal("repair lost progress, event choice or unknown data", result, err, loadErr)
				}
				live, _ := resource.Encode(fake.Record(resource.People, "p"))
				original, _ := resource.Encode(current)
				if !bytes.Equal(live, original) {
					t.Fatal("repair wrote a live record")
				}
			} else {
				after, _ := os.ReadFile(path)
				if err == nil || !bytes.Equal(before, after) {
					t.Fatal("repair hid an unrelated edit or changed the plan", result, err)
				}
			}
			for _, request := range fake.Requests()[start:] {
				if request.Method != "GET" {
					t.Fatal("repair sent a mutation", request)
				}
			}
		})
	}
}
