package write

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestFamilyChildKeepsResolvedHandleNamespace(t *testing.T) {
	for _, tc := range []struct {
		name, action, children string
		input                  resource.Object
		want                   []string
	}{
		{"add", "add", "", resource.Object{"frel": "Adopted", "citation_list": []any{"id:C1"}}, []string{"untouched", "shared"}},
		{"remove", "remove", `,{"ref":"shared","frel":"Birth","mrel":"Birth"}`, nil, []string{"untouched"}},
		{"replace metadata", "replace", `,{"ref":"shared","frel":"Birth","mrel":"Birth"}`, resource.Object{"frel": "Adopted", "citation_list": []any{"id:C1"}}, []string{"untouched", "shared"}},
		{"replace person", "replace", `,{"ref":"shared","frel":"Birth","mrel":"Birth"}`, resource.Object{"ref": "id:shared", "frel": "Adopted"}, []string{"untouched", "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "families", fmt.Sprintf(`{"handle":"family","gramps_id":"F1","father_handle":"","mother_handle":"","child_ref_list":[{"ref":"untouched","frel":"Birth","mrel":"Birth","future":"keep"}%s]}`, tc.children))
			membership := `[]`
			if tc.action != "add" {
				membership = `["family"]`
			}
			fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"shared","gramps_id":"I1","parent_family_list":%s}`, membership))
			fake.SeedJSON(t, "people", `{"handle":"other","gramps_id":"shared","parent_family_list":[]}`)
			fake.SeedJSON(t, "people", `{"handle":"untouched","gramps_id":"I3","parent_family_list":["family"]}`)
			fake.SeedJSON(t, "citations", `{"handle":"citation","gramps_id":"C1"}`)
			input, err := resource.Clone(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			edit, err := (FamilyChildInput{Ref: "id:F1", Child: "handle:shared", Action: tc.action, Input: input}).Prepare()
			if err != nil {
				t.Fatal(err)
			}
			plan, err := edit.plan(context.Background(), resource.NewPlanningLookup(fake.Client()))
			if err != nil {
				t.Fatal(err)
			}
			// The server maintains the members' links in the family write.
			if len(plan.Steps) != 1 {
				t.Fatalf("unexpected person steps: %+v", plan.Steps)
			}
			family := plan.Steps[0].After
			if got := resource.ChildHandles(family); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("child handles = %v, want %v", got, tc.want)
			}
			children, _, err := family.ObjectsField("child_ref_list")
			if err != nil || children[0].Str("future") != "keep" {
				t.Fatal("unrelated child metadata changed", children, err)
			}
			if tc.input["citation_list"] != nil {
				if got := children[1]["citation_list"]; !reflect.DeepEqual(got, []any{"citation"}) {
					t.Fatal("caller evidence reference was not resolved", children[1])
				}
			}
			if !reflect.DeepEqual(input, tc.input) {
				t.Fatal("planning changed caller input", input, tc.input)
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("planning wrote", request)
				}
			}
		})
	}
}

func TestFamilyPlannersLeaveMemberLinksToTheServer(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "families", `{"handle":"f","gramps_id":"F1","father_handle":"","mother_handle":"p1","child_ref_list":[],"future":"keep"}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","family_list":["f"],"future":9007199254740993}`)
	fake.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","family_list":[],"future":"keep"}`)
	mother := "I2"
	plan, err := planFamilyParents(context.Background(), resource.NewPlanningLookup(fake.Client()), FamilyParentInput{Ref: "F1", Mother: &mother})
	if err != nil || len(plan.Steps) != 1 || plan.Steps[0].Type != resource.Families || plan.Steps[0].After.Str("future") != "keep" {
		t.Fatal(plan, err)
	}
	saved := planmodel.Reconciliation{}
	saved.Families, err = PlanSavedFamilies(context.Background(), resource.NewPlanningLookup(fake.Client()), []planmodel.Operation{{Type: "family", Ref: "F1", Family: &planmodel.FamilyInput{Mother: &mother}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Families) != 1 || !reflect.DeepEqual(saved.Families[0].People, planmodel.FamilyMembershipTargets(plan.Steps[0].Before, plan.Steps[0].After)) || !reflect.DeepEqual(saved.Families[0].After, plan.Steps[0].After) {
		t.Fatal("saved and standalone family plans differ", saved, plan)
	}
	mother = "I1"
	noop, err := planFamilyParents(context.Background(), resource.NewLookup(fake.Client()), FamilyParentInput{Ref: "F1", Mother: &mother})
	if err != nil || len(noop.Steps) != 0 || noop.RecordStep != -1 {
		t.Fatal("parent no-op wrote", noop, err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("family planning wrote", request)
		}
	}
}
