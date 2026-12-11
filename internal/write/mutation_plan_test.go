package write

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestMutationPlanPlannedRecordUsesResultStep(t *testing.T) {
	current := resource.Object{"handle": "result", "title": "current"}
	edited := resource.Object{"handle": "result", "title": "edited"}
	related := Step{After: resource.Object{"handle": "related"}}
	plan := MutationPlan{
		Result:     MutationResult{Record: current},
		Steps:      []Step{related, {After: edited}},
		RecordStep: 1,
	}
	if record := plan.PlannedRecord(); !reflect.DeepEqual(record, edited) {
		t.Fatal("planned record lost its edit", record)
	}
	plan.Steps, plan.RecordStep = []Step{related}, -1
	if record := plan.PlannedRecord(); !reflect.DeepEqual(record, current) {
		t.Fatal("related step replaced the unchanged result record", record)
	}
}

func TestMutationPlannerOwnsRecordsAndRetainsOriginalGuards(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "sources", `{"handle":"s","gramps_id":"S1","title":"Old","future":{"number":9007199254740993,"text":"keep"}}`)
	lookup := resource.NewPlanningLookup(fake.Client())
	options := MutationInput{Kind: resource.Sources, Ref: "S1", Sets: []string{"title=New"}}
	plan, err := PlanMutation(context.Background(), lookup, options)
	if err != nil || len(plan.Steps) != 1 || plan.Steps[0].Before.Str("title") != "Old" || plan.Steps[0].After.Str("title") != "New" || plan.Steps[0].After.Obj("future").Str("number") != "9007199254740993" {
		t.Fatal("plan lost stored fields", plan, err)
	}
	plan.Steps[0].After.Obj("future")["text"] = "changed"
	before, err := lookup.ByHandle(context.Background(), options.Kind, "s")
	guards, guardErr := lookup.Originals()
	if err != nil || guardErr != nil || len(guards) != 1 || before.Obj("future").Str("text") != "keep" || guards[0].Record.Obj("future").Str("text") != "keep" {
		t.Fatal("plan changed cached originals", before, guards, err, guardErr)
	}
	options.Sets = []string{"title=Old"}
	noop, err := PlanMutation(context.Background(), lookup, options)
	if err != nil || len(noop.Steps) != 0 || !reflect.DeepEqual(noop.Result.Record, before) {
		t.Fatal("no-op changed record", noop, err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("planning wrote", request)
		}
	}
}

func TestMutationInputComposesNestedFieldsWithoutTakingOwnership(t *testing.T) {
	input, err := resource.DecodeMutationInput([]byte(`{"primary_name":{"first_name":"Input","suffix":"Jr"},"gender":2,"private":true}`))
	if err != nil {
		t.Fatal(err)
	}
	fields := resource.Object{"primary_name": resource.Object{"first_name": "Typed"}, "gender": 0, "private": false}
	options := MutationInput{Kind: resource.People, Ref: "I1", Input: input, Fields: fields, Sets: []string{"primary_name.first_name=Last"}}
	prepared, err := options.Prepare()
	patch := prepared.patch
	if err != nil || patch.Obj("primary_name").Str("first_name") != "Last" || patch.Obj("primary_name").Str("suffix") != "Jr" || patch.Str("gender") != "0" || patch["private"] != false {
		t.Fatal("mutation planner failed to compose nested layers", patch, err)
	}
	patch.Obj("primary_name")["suffix"] = "Changed"
	patch.Obj("primary_name")["first_name"] = "Changed"
	if input.Obj("primary_name").Str("suffix") != "Jr" || fields["primary_name"].(resource.Object).Str("first_name") != "Typed" {
		t.Fatal("mutation planner took ownership of caller layers", input, fields)
	}
	prepared, err = options.Prepare()
	second := prepared.patch
	if err != nil || second.Obj("primary_name").Str("suffix") != "Jr" || second.Obj("primary_name").Str("first_name") != "Last" {
		t.Fatal("reusing mutation input changed its meaning", second, err)
	}
}

func TestMutationPlannerRetainsStructuralChanges(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"add empty object", `{}`, `{"future":{}}`},
		{"replace null with empty object", `{"future":null}`, `{"future":{}}`},
		{"remove null", `{"future":null}`, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := grampsfake.New(t)
			var before, after resource.Object
			if err := jsoninput.Decode([]byte(tc.before), &before); err != nil {
				t.Fatal(err)
			}
			if err := jsoninput.Decode([]byte(tc.after), &after); err != nil {
				t.Fatal(err)
			}
			before["handle"], before["gramps_id"] = "s", "S1"
			fake.Seed(t, "sources", before)
			lookup := resource.NewLookup(fake.Client())
			options := MutationInput{Kind: resource.Sources, Ref: "S1"}
			plan, err := PlanPrepared(t.Context(), lookup, options, func(_ context.Context, _ *resource.Lookup, record resource.Object) (resource.Object, error) {
				delete(record, "future")
				if value, exists := after["future"]; exists {
					record["future"] = value
				}
				return record, nil
			})
			if err != nil || len(plan.Steps) != 1 || plan.RecordStep != 0 || len(plan.Result.Changes) != 1 {
				t.Fatal("structural update was suppressed as a no-op", plan, err)
			}
			original, err := lookup.Find(t.Context(), options.Kind, options.Ref)
			if err != nil || !reflect.DeepEqual(original, plan.Steps[0].Before) {
				t.Fatal("planning changed the cached original", original, err)
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("planning wrote", request)
				}
			}
		})
	}
}

func TestPreparedMutationOwnsLocalEditsAndResolvesReferencesAgain(t *testing.T) {
	options := MutationInput{
		Kind: resource.Citations, Source: new("S1"),
		Input:       resource.Object{"page": "Original page"},
		Adds:        []string{"note_list=N1"},
		LinkAdds:    []string{`media_list={"ref":"O1"}`},
		OriginalURL: new("https://example.org/original"),
		Attributes:  resource.AttributeEdits{Set: []string{"Record number=42"}},
	}
	prepared, err := options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	options.Input["page"] = "Changed page"
	*options.Source, *options.OriginalURL = "S404", "invalid URL"
	options.Adds[0], options.LinkAdds[0], options.Attributes.Set[0] = "invalid list", "invalid link", "invalid attribute"

	for _, prefix := range []string{"first-", "second-"} {
		fake := grampsfake.New(t)
		fake.Seed(t, "sources", resource.Object{"handle": prefix + "source", "gramps_id": "S1"})
		fake.Seed(t, "notes", resource.Object{"handle": prefix + "note", "gramps_id": "N1"})
		fake.Seed(t, "media", resource.Object{"handle": prefix + "media", "gramps_id": "O1"})
		plan, err := prepared.Plan(t.Context(), resource.NewLookup(fake.Client()))
		if err != nil {
			t.Fatal(err)
		}
		record := plan.PlannedRecord()
		if record.Str("page") != "Original page" || record.Str("source_handle") != prefix+"source" ||
			!slices.Equal(resource.HandleValues(record, "note_list"), []string{prefix + "note"}) ||
			!slices.Equal(resource.OriginalURLs(record), []string{"https://example.org/original"}) ||
			resource.AttributeValue(record, "Record number") != "42" {
			t.Fatal("prepared mutation changed with its caller or kept stale handles", record)
		}
		links := resource.List(record["media_list"])
		if len(links) != 1 || links[0].Str("ref") != prefix+"media" {
			t.Fatal("prepared link kept a stale reference or changed with its caller", links)
		}
		links[0]["ref"] = "changed-by-plan-reader"
	}
}
