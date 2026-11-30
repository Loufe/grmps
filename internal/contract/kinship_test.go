package contract_test

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeKinshipContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	people := []resource.Object{}
	for _, name := range []string{"Grandfather", "Grandmother", "Parent one", "Parent two", "Cousin one", "Cousin two", "Unrelated"} {
		people = append(people, s.written(t, "", "people", "create", "--given", name))
	}
	s.command(t, "", "families", "create", "--father", people[0].Str("handle"), "--mother", people[1].Str("handle"), "--child", people[2].Str("handle"), "--child", people[3].Str("handle"))
	s.command(t, "", "families", "create", "--father", people[2].Str("handle"), "--child", people[4].Str("handle"))
	s.command(t, "", "families", "create", "--father", people[3].Str("handle"), "--child", people[5].Str("handle"))
	result := s.command(t, "", "people", "kinship", people[4].Str("gramps_id"), people[5].Str("gramps_id"), "--locale", "en")
	if result["found"] != true || !strings.Contains(result.Obj("closest").Str("relationship_string"), "cousin") || len(resource.List(result["relationships"])) == 0 || len(resource.List(result["common_ancestors"])) != 2 {
		t.Fatal("native cousin names/common ancestors missing", result)
	}
	unrelated := s.command(t, "", "people", "kinship", people[4].Str("handle"), people[6].Str("handle"))
	if unrelated["found"] != false || unrelated.Str("count") != "0" {
		t.Fatal("unrelated native sentinel misinterpreted", unrelated)
	}
	self := s.command(t, "", "people", "kinship", people[4].Str("handle"), people[4].Str("handle"), "--all=false")
	if self["same_person"] != true || self["found"] != true {
		t.Fatal("native same-person identity lost", self)
	}
}
