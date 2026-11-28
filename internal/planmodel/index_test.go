package planmodel

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestReconciliationIndexesStepsGuardsAndFamilies(t *testing.T) {
	plan := Reconciliation{
		Steps:    []SavedStep{{Type: resource.People, After: resource.Object{"handle": "p1"}}},
		Guards:   []resource.RecordSnapshot{{Type: resource.People, Record: resource.Object{"handle": "p2"}}},
		Families: []SavedFamily{{After: resource.Object{"handle": "f1"}}},
	}
	if plan.StepIndex(resource.People, "p1") != 0 || plan.StepIndex(resource.Families, "p1") != -1 || plan.GuardIndex(resource.People, "p2") != 0 || plan.FamilyIndex("f1") != 0 || plan.FamilyIndex("f2") != -1 {
		t.Fatal("index lookup failed", plan)
	}
	if !plan.Covers(resource.People, "p1") || !plan.Covers(resource.People, "p2") || plan.Covers(resource.People, "p3") {
		t.Fatal("coverage misreported")
	}
	plan.AddGuards(
		resource.RecordSnapshot{Type: resource.People, Record: resource.Object{"handle": "p1"}},
		resource.RecordSnapshot{Type: resource.People, Record: resource.Object{"handle": "p2"}},
		resource.RecordSnapshot{Type: resource.People, Record: resource.Object{"handle": "p3"}},
		resource.RecordSnapshot{Type: resource.Families, Record: resource.Object{"handle": "p1"}},
		resource.RecordSnapshot{Type: resource.People, Record: resource.Object{"handle": "p3", "gramps_id": "later read"}},
	)
	if len(plan.Guards) != 3 || plan.GuardIndex(resource.People, "p3") != 1 || plan.GuardIndex(resource.Families, "p1") != 2 || plan.Guards[1].Record.Str("gramps_id") != "" {
		t.Fatal("guards added for covered records, repeated or omitted for new ones", plan.Guards)
	}
	plan.RemoveGuard(resource.People, "p2")
	if plan.GuardIndex(resource.People, "p2") != -1 || plan.GuardIndex(resource.People, "p3") != 0 {
		t.Fatal("guard removal changed the wrong record", plan.Guards)
	}
}
