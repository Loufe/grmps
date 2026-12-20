package reconcile

import (
	"bytes"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func TestIndependentNoteOrderingPreservesProgressAndDependencies(t *testing.T) {
	note := func(handle string) planmodel.SavedStep {
		return planmodel.SavedStep{Type: resource.Notes, After: resource.Object{"handle": handle, "type": "General", "text": map[string]any{"string": handle}}}
	}
	update := func(handle string) planmodel.SavedStep {
		return planmodel.SavedStep{Type: resource.Media, Before: resource.Object{"handle": handle, "description": "Old"}, After: resource.Object{"handle": handle, "description": "New", "note_list": []any{"a", "b"}}}
	}
	completed := note("completed")
	completed.Stored = resource.Object{"handle": "completed", "gramps_id": "N1", "type": "General", "text": resource.Object{"string": "completed"}, "future": "retain"}
	tagged := note("tagged")
	tagged.After["tag_list"] = []any{"future-tag"}
	styled := note("styled")
	styled.After.Obj("text")["tags"] = []any{resource.Object{"name": 8, "value": "gramps://Person/handle/future-person", "ranges": []any{[]any{0, 3}}}}
	unknown := note("unknown")
	unknown.After["future_reference"] = "future-record"
	existing := note("existing")
	existing.Before = resource.Object{"handle": "existing", "text": resource.Object{"string": "Original"}}
	plan := planmodel.Reconciliation{Completed: 1, Steps: []planmodel.SavedStep{completed, update("m1"), note("a"), tagged, styled, unknown, existing, update("m2"), note("b")}, Results: map[string]planmodel.ResultReference{"a": {Type: "note", Handle: "a"}}, Provenance: &planmodel.ImportProvenance{SHA256: "source-checksum"}}
	original := map[string][]byte{}
	for _, step := range plan.Steps {
		encoded, err := resource.Encode(step)
		if err != nil {
			t.Fatal(err)
		}
		original[step.After.Str("handle")] = encoded
	}
	ordered, count := orderIndependentNotes(plan)
	if count != 2 || ordered.Completed != 1 || ordered.Provenance.SHA256 != "source-checksum" || ordered.Results["a"] != plan.Results["a"] {
		t.Fatal("ordering lost recovery state", ordered, count)
	}
	want := []string{"completed", "a", "b", "m1", "tagged", "styled", "unknown", "existing", "m2"}
	for i, step := range ordered.Steps {
		encoded, err := resource.Encode(step)
		if step.After.Str("handle") != want[i] || err != nil || !bytes.Equal(encoded, original[want[i]]) {
			t.Fatal("ordering changed a snapshot or a dependency", i, step, err)
		}
	}
	if plan.Steps[1].After.Str("handle") != "m1" {
		t.Fatal("ordering mutated the caller's step slice")
	}
	if again, count := orderIndependentNotes(ordered); count != 0 || again.Completed != ordered.Completed {
		t.Fatal("ordering is not idempotent")
	}
	before := reconciliationBatching(plan, 50, nil)
	after := reconciliationBatching(ordered, 50, nil)
	if before.CreateBatches != 2 || after.CreateBatches != 2 || before.SingleRecordBatches != 1 || after.SingleRecordBatches != 0 || after.Updates != 3 {
		t.Fatal("preview did not expose actual creation grouping", before, after)
	}
}

func TestFamilySchedulingWaitsForParticipantEditsAndChildEvidence(t *testing.T) {
	family := func(handle, parent string) planmodel.SavedFamily {
		return planmodel.SavedFamily{Before: resource.Object{"handle": handle}, After: resource.Object{"handle": handle, "father_handle": parent}, People: []planmodel.FamilyPerson{{Handle: parent, List: "family_list", Present: true}}}
	}
	early := family("early", "guarded")
	late := family("late", "edited")
	evidence := family("evidence", "guarded")
	evidence.After["child_ref_list"] = []any{map[string]any{"ref": "guarded", "citation_list": []any{"child-citation"}, "note_list": []any{"child-note"}}}
	finished := family("finished", "guarded")
	finished.Stored = resource.Object{"handle": "finished", "unknown": resource.Object{"keep": true}}
	plan := planmodel.Reconciliation{Completed: 2, FamiliesCompleted: 1, Families: []planmodel.SavedFamily{finished, late, evidence, early},
		Guards: []resource.RecordSnapshot{{Type: resource.People, Record: resource.Object{"handle": "guarded"}}, {Type: resource.Families, Record: resource.Object{"handle": "late"}}},
		Steps:  []planmodel.SavedStep{{Type: resource.Families, After: resource.Object{"handle": "early"}}, {Type: resource.Families, After: resource.Object{"handle": "evidence"}}, {Type: resource.People, Before: resource.Object{"handle": "edited"}, After: resource.Object{"handle": "edited", "future": "planned"}}, {Type: resource.Citations, After: resource.Object{"handle": "child-citation"}}, {Type: resource.Notes, After: resource.Object{"handle": "child-note"}}, {Type: resource.Sources, After: resource.Object{"handle": "unrelated"}}},
	}
	before, _ := resource.Encode(plan)
	ordered, ready, changed, err := orderReadyFamilies(plan)
	if err != nil || !changed || ordered.FamiliesCompleted != 1 || len(ready) != 4 || ready[1] != 1 || ready[2] != 3 || ready[3] != 5 || ordered.Families[1].After.Str("handle") != "early" || ordered.Families[2].After.Str("handle") != "late" || ordered.Families[3].After.Str("handle") != "evidence" {
		t.Fatal("family ignored a participant edit or child evidence", ready, err)
	}
	after, _ := resource.Encode(plan)
	originalPrefix, _ := resource.Encode(plan.Families[0])
	orderedPrefix, _ := resource.Encode(ordered.Families[0])
	if !bytes.Equal(before, after) || !bytes.Equal(originalPrefix, orderedPrefix) {
		t.Fatal("scheduling changed the caller or completed recovery snapshot")
	}
	if _, _, changed, err := orderReadyFamilies(ordered); err != nil || changed {
		t.Fatal("family scheduling was not stable", err)
	}
	plan.Guards = nil
	if _, _, _, err := orderReadyFamilies(plan); err == nil {
		t.Fatal("family scheduling accepted unguarded participants")
	}
}

func TestScheduleGroupsCitationsAcrossMediaMetadataUpdates(t *testing.T) {
	create := func(kind resource.Type, handle string) planmodel.SavedStep {
		return planmodel.SavedStep{Type: kind, After: resource.Object{"handle": handle}}
	}
	steps := []planmodel.SavedStep{
		create(resource.Citations, "done"),
		create(resource.Citations, "c1"), create(resource.Media, "placeholder"),
		create(resource.Citations, "c2"), create(resource.Media, "m2"),
		create(resource.Citations, "c3"), create(resource.Citations, "c4"),
	}
	steps[2].After["citation_list"] = []any{"c1"}
	steps[4].Before = resource.Object{"handle": "m2"}
	steps[4].After["citation_list"] = []any{"c2"}
	steps[6].After["media_list"] = []any{map[string]any{"ref": "m2"}}
	plan := planmodel.Reconciliation{Steps: steps, Completed: 1, Uploads: []planmodel.SavedUpload{{Placeholder: "placeholder"}}}
	assertOrder := func(plan planmodel.Reconciliation, want ...string) {
		t.Helper()
		for i, step := range plan.Steps {
			if step.After.Str("handle") != want[i] {
				t.Fatalf("step %d = %s, want %s", i, step.After.Str("handle"), want[i])
			}
		}
	}
	before := reconciliationBatching(plan, 25, nil)
	ordered, ready, _, changed, err := schedulePendingSteps(plan, 25, false)
	if err != nil || !changed {
		t.Fatal("expected reordered metadata", err)
	}
	assertOrder(ordered, "done", "c1", "c2", "c3", "placeholder", "m2", "c4")
	assertOrder(plan, "done", "c1", "placeholder", "c2", "m2", "c3", "c4")
	if after := reconciliationBatching(ordered, 25, ready); before.CreateBatches != 3 || after.CreateBatches != 2 || after.Updates != 2 {
		t.Fatalf("unexpected batches before %+v, after %+v", before, after)
	}
	if recovering, _, _, changed, err := schedulePendingSteps(plan, 25, true); err != nil || changed {
		t.Fatal("recovery changed write order", recovering, err)
	}
	bound := resource.Object{"handle": "uploaded"}
	plan.Uploads[0].Handle, plan.Uploads[0].Original = "uploaded", bound
	if err := bindUpload(&plan, 0); err != nil {
		t.Fatal(err)
	}
	plan.Uploads[0].Verified = true
	applied, _, _, _, err := schedulePendingSteps(plan, 25, false)
	if err != nil {
		t.Fatal(err)
	}
	assertOrder(applied, "done", "c1", "c2", "c3", "uploaded", "m2", "c4")
}

func TestScheduleKeepsMediaUpdatesBehindFamilyBarriers(t *testing.T) {
	create := func(kind resource.Type, handle string) planmodel.SavedStep {
		return planmodel.SavedStep{Type: kind, After: resource.Object{"handle": handle}}
	}
	steps := []planmodel.SavedStep{
		create(resource.Citations, "c1"), create(resource.Media, "m1"),
		create(resource.Citations, "c2"), create(resource.Families, "f1"),
		create(resource.Citations, "c3"),
	}
	steps[1].Before = resource.Object{"handle": "m1"}
	steps[3].After["father_handle"] = "parent"
	plan := planmodel.Reconciliation{
		Steps: steps,
		Families: []planmodel.SavedFamily{{
			Before: resource.Object{"handle": "guarded-family"},
			After:  resource.Object{"handle": "guarded-family", "citation_list": []any{"c1", "c2"}},
		}},
		Guards: []resource.RecordSnapshot{{Type: resource.Families, Record: resource.Object{"handle": "guarded-family"}}},
	}
	ordered, ready, _, changed, err := schedulePendingSteps(plan, 25, false)
	if err != nil || !changed || ready[0] != 2 || ordered.Steps[2].After.Str("handle") != "m1" || ordered.Steps[3].After.Str("handle") != "f1" {
		t.Fatalf("metadata crossed a family barrier: %+v, %v, %v", ordered.Steps, ready, err)
	}
}

func TestScheduleHoistsMetadataBeforeIndependentCitations(t *testing.T) {
	media := func(handle string) planmodel.SavedStep {
		return planmodel.SavedStep{Type: resource.Media, Before: resource.Object{"handle": handle}, After: resource.Object{"handle": handle, "description": "Evidence"}}
	}
	citation := func(handle, ref string) planmodel.SavedStep {
		return planmodel.SavedStep{Type: resource.Citations, After: resource.Object{"handle": handle, "media_list": []any{map[string]any{"ref": ref}}}}
	}
	plan := planmodel.Reconciliation{Steps: []planmodel.SavedStep{
		media("m1"), citation("c1", "m1"), media("m2"), citation("c2", "m2"),
		{Type: resource.Events, After: resource.Object{"handle": "e1", "citation_list": []any{"c1", "c2"}}},
	}}
	ordered, ready, _, changed, err := schedulePendingSteps(plan, 25, false)
	if err != nil || !changed || reconciliationBatching(ordered, 25, ready).CreateBatches != 1 {
		t.Fatalf("expected a single creation batch: %+v, %v", ordered.Steps, err)
	}
	for i, want := range []string{"m1", "m2", "c1", "c2", "e1"} {
		if got := ordered.Steps[i].After.Str("handle"); got != want {
			t.Fatalf("step %d = %s, want %s", i, got, want)
		}
	}
	plan.Steps[2].After["citation_list"] = []any{"c1"}
	if _, _, _, changed, err := schedulePendingSteps(plan, 25, false); err != nil || changed {
		t.Fatalf("metadata crossed its citation dependency: changed = %t, %v", changed, err)
	}
}
