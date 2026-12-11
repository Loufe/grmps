package write

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestEventPlannerPreservesAlternateRolesAndRejectsInvalidPrimary(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "events", `{"handle":"e","gramps_id":"E1","type":"Birth"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","event_ref_list":[{"ref":"e","role":"Witness","future":"keep"}],"birth_ref_index":-1,"death_ref_index":-1}`)
	mutation, err := (MutationInput{Kind: resource.Events, Ref: "E1"}).PrepareRecord()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := mutation.PlanEvent(context.Background(), resource.NewPlanningLookup(fake.Client()), []planmodel.EventLinkInput{{To: "person:I1", Input: resource.Object{"role": "Primary"}, Primary: "birth"}})
	if err != nil || plan.RecordStep != -1 || len(plan.Steps) != 1 {
		t.Fatal(plan, err)
	}
	links := resource.List(plan.Steps[0].After["event_ref_list"])
	if len(links) != 2 || links[0].Str("role") != "Witness" || links[0].Str("future") != "keep" || links[1].Str("role") != "Primary" || plan.Steps[0].After.Str("birth_ref_index") != "1" {
		t.Fatal("event selection lost metadata", plan)
	}
	start := len(fake.Requests())
	if _, err := mutation.PlanEvent(context.Background(), resource.NewLookup(fake.Client()), []planmodel.EventLinkInput{{To: "family:F1", Input: resource.Object{"role": "Primary"}, Primary: "birth"}}); err == nil || len(fake.Requests()) != start {
		t.Fatal("invalid primary subject read or wrote", err)
	}
}

func TestEventPlannerKeepsPerSubjectMetadataAndExactRoles(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "events", `{"handle":"e","gramps_id":"E1","type":"Birth"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1}`)
	fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","text":{"string":"Participation evidence"}}`)
	input := resource.Object{"role": "primary", "private": true, "note_list": []any{"N1"}, "future": map[string]any{"number": json.Number("9007199254740993")}}
	links := EventLinks{{To: "person:I1", Input: input}, {To: "person:I1", Input: resource.Object{"role": "Witness", "private": false}}}
	mutation, err := (MutationInput{Kind: resource.Events, Ref: "E1"}).PrepareRecord()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := mutation.PlanEvent(t.Context(), resource.NewLookup(fake.Client()), links)
	if err != nil || len(plan.Steps) != 1 {
		t.Fatal(plan, err)
	}
	refs := resource.List(plan.Steps[0].After["event_ref_list"])
	if len(refs) != 2 || refs[0].Str("role") != "primary" || refs[0]["private"] != true || refs[0].Obj("future").Str("number") != "9007199254740993" || !slices.Equal(resource.HandleValues(refs[0], "note_list"), []string{"n"}) || refs[1]["private"] != false {
		t.Fatal("native association metadata changed", refs)
	}
	if input["ref"] != nil || input["note_list"].([]any)[0] != "N1" {
		t.Fatal("planner mutated caller's participation input", input)
	}
	if len(fake.Requests()) == 0 {
		t.Fatal("fixture did not resolve records")
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("planning wrote to server", request)
		}
	}
}
