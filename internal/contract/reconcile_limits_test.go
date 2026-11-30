package contract_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestNativeReconciliationLimitsBoundEachEventTypeEdit(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Synthetic", "--input", `{"private":true}`)
	first := s.written(t, "", "events", "create", "--type", "Birth", "--to", "person:"+person.Str("handle"), "--primary", "birth")
	second := s.written(t, "", "events", "create", "--type", "Residence", "--to", "person:"+person.Str("handle"))
	plan, err := reconcile.Prepare(t.Context(), s.client, []planmodel.Operation{
		{Type: "event", Ref: "handle:" + first.Str("handle"), Input: resource.Object{"type": "birth"}},
		{Type: "event", Ref: "handle:" + second.Str("handle"), Input: resource.Object{"type": "Birth"}},
	})
	if err != nil || plan.Work() != (planmodel.Work{RecordChanges: 4}) {
		t.Fatal("event-type edits were not bounded per call", plan, err)
	}
	plan.Limits.MaxRecordChanges = 4
	path := filepath.Join(t.TempDir(), "plan.json")
	savePlan(t, path, plan)
	result := s.command(t, "", "reconcile", "apply", path, "--batch-size", "1")
	if result["verified"] != true || result.Obj("result").Obj("work").Str("record_changes") != "4" || s.stored(t, resource.People, person.Str("handle")).Str("birth_ref_index") != "1" {
		t.Fatal("native effects exceeded or disagreed with their reviewed bound", result)
	}
	saved, err := reconcile.Load(t.Context(), path)
	if err != nil || saved.Completed != 2 || len(saved.NativeEffects) != 3 || saved.Work() != (planmodel.Work{RecordChanges: 4}) {
		t.Fatal("aggregation or completed progress reset event bounds", saved, err)
	}
	if err := (planmodel.PlanLimits{MaxRecordChanges: 3}).Check(saved); err == nil {
		t.Fatal("completed native effects escaped a tighter resume cap")
	}
}

// savePlan writes a reconciliation plan file as prepare --save would.
func savePlan(t *testing.T, path string, plan planmodel.Reconciliation) {
	t.Helper()
	data, err := resource.Encode(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
