package resource

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestFamilySummaryRetainsNativeRelationshipAndCompleteChildren(t *testing.T) {
	var family Object
	if err := jsoninput.DecodeStrict([]byte(`{"handle":"f","gramps_id":"F1","type":"Married","father_handle":"father","mother_handle":"mother","child_ref_list":[{"ref":"second","frel":"Adopted","mrel":"Birth","private":true,"citation_list":["c"],"note_list":["n"],"future":9007199254740993},{"ref":"first","frel":"Birth","mrel":"Foster"}]}`), &family); err != nil {
		t.Fatal(err)
	}
	summary := Families.Summary().Of(family)
	if summary.Str("relationship") != "Married" || summary.Str("father_handle") != "father" || summary.Str("mother_handle") != "mother" || !reflect.DeepEqual(summary["child_references"], family["child_ref_list"]) || !reflect.DeepEqual(summary["children"], []string{"second", "first"}) {
		t.Fatal("native family summary lost relationship or child reference metadata", summary)
	}
	family["profile"] = map[string]any{"father": map[string]any{"name_display": "Father name"}, "relationship": "Stale display type"}
	summary = Families.Summary().Of(family)
	if summary.Str("father") != "Father name" || summary.Str("relationship") != "Married" || !reflect.DeepEqual(summary["child_references"], family["child_ref_list"]) {
		t.Fatal("profile display replaced authoritative native family fields", summary)
	}
}

func TestNewFamilyMemberIdentityChecks(t *testing.T) {
	for _, test := range []struct {
		father, mother string
		children       []string
	}{{"p1", "p1", nil}, {"p1", "", []string{"p1"}}, {"", "p2", []string{"p2"}}, {"", "", []string{""}}} {
		if _, err := NewFamilyMembers(test.father, test.mother, test.children, "Birth", "Birth", nil, nil); err == nil {
			t.Fatalf("accepted invalid family: %v", test)
		}
	}
}
