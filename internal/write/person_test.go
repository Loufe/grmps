package write

import (
	"fmt"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestPersonCreateAppendsListFlagsToInput(t *testing.T) {
	input := resource.Object{
		"primary_name":    map[string]any{"surname_list": []any{map[string]any{"surname": "Maternal", "primary": true}}, "citation_list": []any{"C1"}},
		"alternate_names": []any{map[string]any{"first_name": "Input"}},
		"citation_list":   []any{"C2"},
	}
	mutation, err := PersonCreate{MutationInput: MutationInput{Input: input}, Surname: new("Paternal"), AlternateNames: []string{"Flag|Name"}, Citations: []string{"C3"}, NameCitations: []string{"C4"}}.Mutation()
	if err != nil {
		t.Fatal(err)
	}
	patch := mutation.Input
	name := patch.Obj("primary_name")
	surnames := resource.List(name["surname_list"])
	if len(surnames) != 2 || surnames[1].Str("surname") != "Paternal" || surnames[1]["primary"] != false {
		t.Fatalf("surname replaced the input list or claimed primary: %v", surnames)
	}
	if fmt.Sprint(patch["citation_list"]) != "[C2 C3]" || fmt.Sprint(name["citation_list"]) != "[C1 C4]" {
		t.Fatalf("citations replaced the input lists: %v", patch)
	}
	if names := resource.List(patch["alternate_names"]); len(names) != 2 || names[0].Str("first_name") != "Input" || names[1].Str("first_name") != "Flag" {
		t.Fatalf("alternate names replaced the input list: %v", names)
	}
	if len(resource.List(input["alternate_names"])) != 1 {
		t.Fatal("creation changed the caller's input")
	}
}
