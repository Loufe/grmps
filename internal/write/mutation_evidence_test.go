package write

import (
	"context"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestEvidencePlannerCombinesSubjectsAndKeepsNoOpGuards(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1","source_handle":"s"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","citation_list":["c"],"primary_name":{"first_name":"Person","citation_list":[],"future":"keep"}}`)
	lookup := resource.NewPlanningLookup(fake.Client())
	mutation, err := (MutationInput{Kind: resource.Citations, Ref: "C1"}).PrepareRecord()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := mutation.PlanEvidence(context.Background(), lookup, []string{"person:I1", "person:I1/primary_name.citation_list", "person:I1/primary_name.citation_list"})
	if err != nil || plan.RecordStep != -1 || len(plan.Steps) != 1 || len(plan.Result.Linked) != 2 || plan.Steps[0].After.Obj("primary_name").Str("future") != "keep" || len(resource.HandleValues(plan.Steps[0].After.Obj("primary_name"), "citation_list")) != 1 {
		t.Fatal("attachments were not combined", plan, err)
	}
	noop, err := mutation.PlanEvidence(context.Background(), lookup, []string{"person:I1"})
	guards, guardErr := lookup.Originals()
	if err != nil || guardErr != nil || len(noop.Steps) != 0 || len(guards) != 2 {
		t.Fatal("no-op subjects lost guards", noop, guards, err, guardErr)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("planning wrote", request)
		}
	}
}
