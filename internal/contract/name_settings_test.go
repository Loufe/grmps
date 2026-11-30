package contract_test

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeNameFormatsAndSurnameGroups(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	formats := s.command(t, "", "names", "formats", "list")
	if len(resource.List(formats["formats"])) < 6 || formats["complete"] != true {
		t.Fatal("native formats/built-in discovery incomplete", formats)
	}
	format := s.command(t, "", "names", "formats", "get", "2")
	if format["active"] != true {
		t.Fatal("native built-in format unavailable", format)
	}
	person := s.written(t, "", "people", "create", "--input", `{"primary_name":{"first_name":"Synthetic","surname_list":[{"surname":"Surname","primary":true}]},"alternate_names":[{"first_name":"Alternate","surname_list":[{"surname":"Other","primary":true}],"type":"Also Known As","private":true}]}`)
	before := s.stored(t, resource.People, person.Str("handle"))
	preview := s.command(t, "", "names", "people", "edit", person.Str("gramps_id"), "--format-number", "2", "--group-as", "Synthetic grouping", "--dry-run")
	edit := s.command(t, "", "names", "people", "edit", person.Str("handle"), "--format-number", "2", "--group-as", "Synthetic grouping", "--expect", preview.Str("review_hash"))
	if edit["verified"] != true {
		t.Fatal("native name settings not verified", edit)
	}
	stored := s.stored(t, resource.People, person.Str("handle"))
	if stored.Obj("primary_name").Str("display_as") != "2" || stored.Obj("primary_name").Str("group_as") != "Synthetic grouping" || !reflect.DeepEqual(before["alternate_names"], stored["alternate_names"]) {
		t.Fatal("native settings changed another name", stored)
	}
	repeat := s.command(t, "", "names", "people", "edit", person.Str("gramps_id"), "--format-number", "2", "--group-as", "Synthetic grouping")
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("identical settings dispatched", repeat)
	}
	s.command(t, "", "names", "people", "edit", person.Str("gramps_id"), "--name", "0", "--format-number", "4", "--group-as", "Alternate grouping")
	s.command(t, "", "names", "people", "edit", person.Str("gramps_id"), "--clear-group")
	names := s.command(t, "", "names", "people", "get", person.Str("gramps_id"))
	if names.Obj("primary_name").Str("group_as") != "" || resource.List(names["alternate_names"])[0].Str("group_as") != "Alternate grouping" {
		t.Fatal("selected grouping clear changed another name", names)
	}
	mapping := s.command(t, "", "names", "groups", "get", "Synthetic Ä Surname")
	if mapping.Str("group") != "Synthetic Ä Surname" {
		t.Fatal("unmapped surname default differs", mapping)
	}
	preview = s.command(t, "", "names", "groups", "set", "Synthetic Ä Surname", "Canonical & Group", "--dry-run")
	edit = s.command(t, "", "names", "groups", "set", "Synthetic Ä Surname", "Canonical & Group", "--expect", preview.Str("review_hash"))
	if edit["verified"] != true {
		t.Fatal("native mapping not verified", edit)
	}
	repeat = s.confirmed(t, "", "names", "groups", "set", "Synthetic Ä Surname", "Canonical & Group")
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("identical surname mapping dispatched", repeat)
	}
	reset := s.command(t, "", "names", "groups", "reset", "Synthetic Ä Surname")
	if reset["verified"] != true || reset.Obj("result").Obj("before").Str("group") != "Canonical & Group" {
		t.Fatal("unreviewed reset did not report the previous mapping", reset)
	}
	groups := s.command(t, "", "names", "groups", "list")
	if groups.Str("count") != "1" || resource.List(groups["mappings"])[0].Str("group") != "Synthetic Ä Surname" {
		t.Fatal("reset did not retain native explicit self-mapping", groups)
	}
}
