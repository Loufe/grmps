package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestFamilyCreateWithMissingParentEvidenceAndReciprocalLinks(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"father","gramps_id":"I1","family_list":["old-spouse-family"],"future":9007199254740993}`)
	server.SeedJSON(t, "people", `{"handle":"child","gramps_id":"I2","parent_family_list":["old-parent-family"],"future":{"keep":"metadata"}}`)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	server.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1"}`)
	args := append(slices.Clone(base), "families", "create", "--father", "I1", "--child", "I2", "--child", "child", "--relationship", "Married", "--set", "type=Unknown", "--father-relation", "Adopted", "--child-citation", "C1", "--child-note", "N1", "--add", "citation_list=C1")
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil {
		t.Fatal(err)
	}
	var preview resource.Object
	if err := jsoninput.Decode([]byte(out), &preview); err != nil {
		t.Fatal(err)
	}
	// The server maintains the members' links in the family write.
	if len(resource.List(preview["steps"])) != 1 || len(mutations(server.Requests())) != 0 || strings.Contains(out, "future") {
		t.Fatalf("preview planned person writes, duplicated child or wrote: %s", out)
	}
	out, _, err = execute(t, "", args...)
	if err != nil {
		t.Fatal(err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	handle := result.Obj("result").Str("handle")
	family, father, child := server.Record(resource.Families, handle), server.Record(resource.People, "father"), server.Record(resource.People, "child")
	refs := resource.List(family["child_ref_list"])
	if family.Str("father_handle") != "father" || family.Str("mother_handle") != "" || family.Str("type") != "Unknown" || len(refs) != 1 || refs[0].Str("ref") != "child" || refs[0].Str("frel") != "Adopted" || refs[0].Str("mrel") != "Birth" || fmt.Sprint(refs[0]["citation_list"]) != "[c1]" || fmt.Sprint(refs[0]["note_list"]) != "[n1]" || fmt.Sprint(family["citation_list"]) != "[c1]" || len(server.Records(resource.People)) != 2 {
		t.Fatalf("family invented a parent or lost evidence: %v", family)
	}
	if fmt.Sprint(father["family_list"]) != "[old-spouse-family "+handle+"]" || father.Str("future") != "9007199254740993" || fmt.Sprint(child["parent_family_list"]) != "[old-parent-family "+handle+"]" || child.Obj("future").Str("keep") != "metadata" || len(mutations(server.Requests())) != 1 {
		t.Fatalf("reciprocal updates lost metadata or existing links: %v, %v", father, child)
	}
	start := len(mutations(server.Requests()))
	for _, flags := range [][]string{
		{"--father", "I1", "--mother", "father"},
		{"--father", "I1", "--child", "father"},
		{"--mother", "I999"},
		{"--child", "I2", "--child-citation", "C999"},
		{"--child-citation", "C1"},
		{"--child", "I2", "--father-relation", ""},
	} {
		if _, _, err := execute(t, "", append(append(append([]string{}, base...), "families", "create"), flags...)...); err == nil || len(mutations(server.Requests())) != start {
			t.Fatalf("invalid family wrote records: %v, %v", flags, err)
		}
	}
}
