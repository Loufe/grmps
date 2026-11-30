package reconcile

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestInvalidPrimaryRejectsSavedPlanBeforeWrites(t *testing.T) {
	for _, vital := range []string{"Birth", "Death"} {
		t.Run(vital, func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"claim","type":%q}`, vital))
			fake.SeedJSON(t, "people", `{"handle":"p","gender":2,"birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"claim","role":"Primary","future":"evidence"}]}`)
			before := fake.Record(resource.People, "p")
			field := "death_ref_index"
			if vital == "Death" {
				field = "birth_ref_index"
			}
			before[field] = 2
			fake.Seed(t, "people", before)
			after, _ := resource.Clone(before)
			after["gender"] = 1
			steps := []write.Step{{Type: resource.Notes, After: resource.Object{"handle": "n", "text": map[string]any{"string": "Planned evidence"}}}, {Type: resource.People, Before: before, After: after}}
			if _, err := testWriter(t, fake.Writer()).session.Execute(t.Context(), steps); err == nil || !strings.Contains(err.Error(), "invalid") {
				t.Fatal("implicit vital choice was accepted", err)
			}
			server, tree, err := endpoint.Binding(t.Context(), fake.Client())
			if err != nil {
				t.Fatal(err)
			}
			plan := planmodel.Reconciliation{Server: server, Tree: tree, Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}}
			for _, step := range steps {
				plan.Steps = append(plan.Steps, planmodel.SavedStep{Type: step.Type, Before: step.Before, After: step.After})
			}
			path := filepath.Join(t.TempDir(), "plan.json")
			if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := loadAndApply(t.Context(), fake.Writer(), path, ApplyOptions{BatchSize: 1}); err == nil || !strings.Contains(err.Error(), "invalid") {
				t.Fatal("saved plan bypassed vital preflight", err)
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("preflight rejection left partial writes", request)
				}
			}
		})
	}
}
