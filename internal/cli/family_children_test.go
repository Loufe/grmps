package cli

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestFamilyChildOrderPreservesCompleteLinks(t *testing.T) {
	t.Parallel()
	s, base := recordServer(t)
	s.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","parent_family_list":["f1","other"]}`)
	s.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","parent_family_list":["f1"]}`)
	s.SeedJSON(t, "people", `{"handle":"p3","gramps_id":"I3","parent_family_list":[]}`)
	s.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","child_ref_list":[{"ref":"p1","frel":"Birth","mrel":"Birth","citation_list":["c1"],"note_list":["n1"],"private":true,"future":9007199254740993},{"ref":"p2","frel":"Adopted","mrel":"Birth","citation_list":[],"note_list":[]}]}`)
	args := append(slices.Clone(base), "families", "reorder-children", "F1")
	before := resource.List(s.Record(resource.Families, "f1")["child_ref_list"])
	person := s.Record(resource.People, "p1")
	preview := executeImport(t, args, "I2", "p1", "--dry-run")
	hash := preview.Str("review_hash")
	if hash == "" || len(mutations(s.Requests())) != 0 {
		t.Fatalf("preview wrote or omitted the review hash: %v", preview)
	}
	if _, _, err := execute(t, "", append(slices.Clone(args), "I2", "p1")...); err == nil || len(mutations(s.Requests())) != 0 {
		t.Fatalf("unreviewed reorder was accepted: %v", err)
	}
	for _, order := range [][]string{{"I2"}, {"I2", "p2"}, {"I2", "I3"}} {
		if _, _, err := execute(t, "", append(append(slices.Clone(args), order...), "--expect", hash)...); err == nil || len(mutations(s.Requests())) != 0 {
			t.Fatalf("invalid child order %v was accepted: %v", order, err)
		}
	}
	apply := append(slices.Clone(args), "I2", "p1", "--expect", hash)
	executeImport(t, apply)
	if _, _, err := execute(t, "", apply...); err == nil || !strings.Contains(err.Error(), "changed since review") {
		t.Fatalf("stale reorder preview was accepted: %v", err)
	}
	after := resource.List(s.Record(resource.Families, "f1")["child_ref_list"])
	if !reflect.DeepEqual(after, []resource.Object{before[1], before[0]}) ||
		!reflect.DeepEqual(s.Record(resource.People, "p1"), person) || len(mutations(s.Requests())) != 1 {
		t.Fatalf("reordering changed link data or wrote more than once: %v", after)
	}
}

func TestChildEvidenceSelectorsPreserveNativeLinks(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, stored, selector string
	}{
		{"empty", `"citation_list":[],"note_list":[]`, `"citation_list":[],"note_list":[]`},
		{"nonempty", `"citation_list":["c1"],"note_list":["n1"]`, `"citation_list":["C1"],"note_list":["N1"]`},
		{"empty citations", `"citation_list":[],"note_list":["n1"]`, `"citation_list":[],"note_list":["N1"]`},
		{"empty notes", `"citation_list":["c1"],"note_list":[]`, `"citation_list":["C1"],"note_list":[]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, base := recordServer(t)
			s.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","parent_family_list":["other","f1"]}`)
			s.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","parent_family_list":["f1"]}`)
			s.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","child_ref_list":[{"ref":"p1","frel":"Birth","mrel":"Birth",`+test.stored+`,"private":true,"future":9007199254740993},{"ref":"p2","frel":"Adopted","mrel":"Birth","citation_list":[],"note_list":[],"future":"other child"}]}`)
			for kind, id := range map[string]string{"citations": "C", "notes": "N"} {
				for _, suffix := range []string{"1", "2"} {
					s.Seed(t, kind, resource.Object{"handle": strings.ToLower(id) + suffix, "gramps_id": id + suffix})
				}
			}
			before := s.Record(resource.Families, "f1")
			personBefore := s.Record(resource.People, "p1")
			childBefore, _ := resource.Clone(resource.List(before["child_ref_list"])[0])
			citations := append(resource.HandleValues(childBefore, "citation_list"), "c2")
			notes := append(resource.HandleValues(childBefore, "note_list"), "n2")
			patch := resource.Object{"citation_list": resource.StringArray(citations), "note_list": resource.StringArray(notes)}
			body, _ := resource.Encode(patch)
			args := append(slices.Clone(base), "families", "replace-child", "F1", "I1", "--match", "{"+test.selector+"}", "--input", string(body))
			if _, _, err := execute(t, "", append(args, "--dry-run")...); err != nil || len(mutations(s.Requests())) != 0 {
				t.Fatalf("guarded preview failed or wrote: %v", err)
			}
			if _, _, err := execute(t, "", args...); err != nil {
				t.Fatalf("native evidence selector rejected selected child: %v", err)
			}
			after := s.Record(resource.Families, "f1")
			childAfter := resource.List(after["child_ref_list"])[0]
			childBefore["citation_list"], childBefore["note_list"] = patch["citation_list"], patch["note_list"]
			if !reflect.DeepEqual(childAfter, childBefore) || !reflect.DeepEqual(resource.List(after["child_ref_list"])[1], resource.List(before["child_ref_list"])[1]) || !reflect.DeepEqual(s.Record(resource.People, "p1"), personBefore) {
				t.Fatalf("child evidence update lost metadata, another child, or reciprocal membership: %v", after)
			}
			start := len(s.Requests())
			if _, _, err := execute(t, "", append(base, "families", "replace-child", "F1", "I1", "--match", string(body), "--input", string(body))...); err != nil || len(mutations(s.Requests()[start:])) != 0 {
				t.Fatalf("repeat guarded child update was not a no-op: %v", err)
			}
		})
	}
}

func TestFamilyChildEditsPreserveEvidenceAndReciprocalMembership(t *testing.T) {
	t.Parallel()
	s, base := recordServer(t)
	s.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","father_handle":"dad","mother_handle":"","child_ref_list":[],"future":9007199254740993}`)
	for _, id := range []string{"dad", "one", "two"} {
		s.Seed(t, "people", resource.Object{"handle": id, "gramps_id": id, "parent_family_list": []string{"other"}})
	}
	s.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	s.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1"}`)
	add := append(slices.Clone(base), "families", "add-child", "F1", "one", "--input", `{"frel":"Adopted","citation_list":["C1"],"note_list":["N1"],"private":true}`)
	out, _, err := execute(t, "", append(add, "--dry-run")...)
	if err != nil || len(mutations(s.Requests())) != 0 || !strings.Contains(out, "child_ref_list") || strings.Contains(out, "parent_family_list") {
		t.Fatalf("preview: %s, %v", out, err)
	}
	if _, _, err := execute(t, "", add...); err != nil {
		t.Fatal(err)
	}
	child := resource.List(s.Record(resource.Families, "f1")["child_ref_list"])[0]
	if child.Str("frel") != "Adopted" || child.Str("mrel") != "Birth" || fmt.Sprint(child["citation_list"]) != "[c1]" || child["private"] != true || fmt.Sprint(s.Record(resource.People, "one")["parent_family_list"]) != "[other f1]" {
		t.Fatalf("lost child data: %v", child)
	}
	family := s.Record(resource.Families, "f1")
	resource.List(family["child_ref_list"])[0]["future"] = "keep"
	s.Seed(t, "families", family)
	start := len(s.Requests())
	if _, _, err := execute(t, "", append(base, "families", "add-child", "F1", "one")...); err != nil || len(mutations(s.Requests()[start:])) != 0 {
		t.Fatalf("default add overwrote a retained relationship: %v", err)
	}
	if _, _, err := execute(t, "", append(base, "families", "replace-child", "F1", "one", "--input", `{"ref":"two","mrel":"Foster"}`)...); err != nil {
		t.Fatal(err)
	}
	child = resource.List(s.Record(resource.Families, "f1")["child_ref_list"])[0]
	if child.Str("ref") != "two" || child.Str("future") != "keep" || child.Str("frel") != "Adopted" || fmt.Sprint(child["citation_list"]) != "[c1]" || fmt.Sprint(s.Record(resource.People, "one")["parent_family_list"]) != "[other]" || fmt.Sprint(s.Record(resource.People, "two")["parent_family_list"]) != "[other f1]" {
		t.Fatalf("replacement lost data: %v", child)
	}
	if _, _, err := execute(t, "", append(base, "families", "remove-child", "F1", "two")...); err != nil {
		t.Fatal(err)
	}
	start = len(s.Requests())
	if _, _, err := execute(t, "", append(base, "families", "remove-child", "F1", "two")...); err != nil || len(mutations(s.Requests()[start:])) != 0 || fmt.Sprint(s.Record(resource.People, "two")["parent_family_list"]) != "[other]" {
		t.Fatalf("removal: %v", err)
	}
	for _, args := range [][]string{{"add-child", "F1", "dad"}, {"add-child", "F1", "one", "--input", `{"citation_list":["C999"]}`}, {"replace-child", "F1", "one", "--input", `{"future":"typo"}`}} {
		if _, _, err := execute(t, "", append(append(append([]string{}, base...), "families"), args...)...); err == nil || len(mutations(s.Requests()[start:])) != 0 {
			t.Fatalf("invalid child edit wrote: %v", err)
		}
	}
}

func TestChildSelectorsKeepOtherRelationshipsForSamePerson(t *testing.T) {
	t.Parallel()
	s, base := recordServer(t)
	s.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","parent_family_list":["f1"]}`)
	s.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","child_ref_list":[{"ref":"p1","frel":"Birth","mrel":"Birth","future":"birth"},{"ref":"p1","frel":"Adopted","mrel":"Birth","future":"adopted"}]}`)
	args := append(slices.Clone(base), "families", "remove-child", "F1", "I1")
	if _, _, err := execute(t, "", args...); err == nil || len(mutations(s.Requests())) != 0 {
		t.Fatal("ambiguous child selector wrote")
	}
	if _, _, err := execute(t, "", append(args, "--match", `{"frel":"Adopted"}`)...); err != nil || fmt.Sprint(s.Record(resource.People, "p1")["parent_family_list"]) != "[f1]" || resource.List(s.Record(resource.Families, "f1")["child_ref_list"])[0].Str("future") != "birth" {
		t.Fatalf("removed a retained reciprocal relationship: %v", err)
	}
}
