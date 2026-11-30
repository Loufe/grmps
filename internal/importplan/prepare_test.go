package importplan

import (
	"context"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestBindGuardsProtectsNotesReadWhileRulingOutReuse(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "notes", `{"handle":"qualification","type":"General","text":{"string":"Earlier qualification"},"private":false}`)
	original := fake.Record(resource.Notes, "qualification")
	prepared := Prepared{Guards: []resource.RecordSnapshot{{Type: resource.Notes, Record: original}}}
	plan := planmodel.Reconciliation{Guards: []resource.RecordSnapshot{}}
	guards, err := prepared.BindGuards(context.Background(), fake.Client(), plan)
	if err != nil {
		t.Fatal(err)
	}
	plan.Guards = append(plan.Guards, guards...)
	if len(plan.Guards) != 1 {
		t.Fatal("unmatched owned note was not guarded")
	}
	guards, err = prepared.BindGuards(context.Background(), fake.Client(), plan)
	plan.Guards = append(plan.Guards, guards...)
	if err != nil || len(plan.Guards) != 1 {
		t.Fatal("guard binding duplicated or changed a guard", err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("guard binding wrote to the server")
		}
	}

	// A new unknown field also represents an intervening edit and must stop
	// preparation, even when all fields understood by conversion still agree.
	changed, err := resource.Clone(original)
	if err != nil {
		t.Fatal(err)
	}
	changed["future_evidence"] = "another editor"
	fake.Seed(t, "notes", changed)
	for _, existingPlan := range []planmodel.Reconciliation{
		{Guards: []resource.RecordSnapshot{}},
		{Steps: []planmodel.SavedStep{{Type: resource.Notes, Before: changed, After: changed}}, Guards: []resource.RecordSnapshot{}},
	} {
		guards, err := prepared.BindGuards(context.Background(), fake.Client(), existingPlan)
		if err == nil || !strings.Contains(err.Error(), "changed during preparation") {
			t.Fatal("stale conversion read accepted", err)
		}
		if len(guards) != 0 {
			t.Fatal("failed preparation partially bound guards")
		}
	}
}

func TestExistingSourceNoteReusesManualFormattingAndMorePrivateEvidence(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "notes", `{"handle":"evidence","type":"Source text","private":true,"format":1,"text":{"string":"Source event details:\nLiteral evidence","tags":[{"name":"bold","ranges":[[0,6]]}]},"future":"Keep this"}`)
	p := planner{lookup: resource.NewLookup(fake.Client())}
	input := resource.Object{"type": "Source text", "private": false, "text": resource.Object{"string": "Source event details:\nLiteral evidence"}}
	handle, err := p.existingNote(t.Context(), resource.Object{"note_list": []any{"evidence"}}, input)
	if err != nil || handle != "evidence" {
		t.Fatal("manual formatting or stricter privacy prevented reuse", handle, err)
	}
	input["private"] = true
	note := fake.Record(resource.Notes, "evidence")
	note["private"] = false
	fake.Seed(t, "notes", note)
	p.lookup = resource.NewLookup(fake.Client())
	handle, err = p.existingNote(t.Context(), resource.Object{"note_list": []any{"evidence"}}, input)
	if err != nil || handle != "" {
		t.Fatal("private source evidence reused a public note", handle, err)
	}
}

func TestEmptySourceFieldsCreateNoEvidenceNote(t *testing.T) {
	p := planner{matches: map[string]*Match{}, notes: map[string]bool{}}
	r := collection.Record{Ref: "source:1", Kind: "source", Fields: []collection.Field{{Name: "Author"}, {Name: "Publication"}}}
	if err := p.recordNotes(t.Context(), r); err != nil || len(p.operations) != 0 {
		t.Fatal("empty source fields produced an evidence note", p.operations, err)
	}
}
