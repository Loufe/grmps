package contract_test

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeRepeatedItemOrderContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	source := s.written(t, "", "sources", "create", "--title", "Address register")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "12")
	note := s.written(t, "", "notes", "create", "--text", "Native address context")
	person := s.written(t, "", "people", "create", "--given", "Maria", "--surname", "Original", "--set", `urls=[{"path":"https://example.org/old","type":"Web Home","private":true}]`, "--set", `address_list=[{"city":"Original town","citation_list":["`+citation.Str("handle")+`"],"note_list":["`+note.Str("handle")+`"]}]`)
	handle := person.Str("handle")
	before := s.stored(t, resource.People, handle)
	urls := resource.List(before["urls"])
	anchor, _ := resource.ItemSelector(urls[0])
	s.command(t, "", "people", "add-item", handle, "--list", "urls", "--set", "path=https://example.org/new", "--set", "type=Web Home", "--before", anchor)
	s.command(t, "", "people", "add-item", handle, "--list", "address_list", "--input", `{"city":"New town","date":"about 1900","citation_list":["`+citation.Str("gramps_id")+`"],"note_list":["`+note.Str("gramps_id")+`"]}`)
	s.command(t, "", "people", "add-item", handle, "--list", "primary_name.surname_list", "--set", "surname=Second", "--set", "primary=false", "--set", "origintype=Inherited")
	stored := s.stored(t, resource.People, handle)
	if got := resource.List(stored["urls"]); len(got) != 2 || got[0].Str("path") != "https://example.org/new" || !reflect.DeepEqual(got[1], urls[0]) {
		t.Fatal("native URL insertion changed retained entry", stored)
	}
	addresses := resource.List(stored["address_list"])
	if len(addresses) != 2 || !reflect.DeepEqual(addresses[0], resource.List(before["address_list"])[0]) || dates.DateText(addresses[1].Obj("date")) != "about 1900" || len(resource.HandleValues(addresses[1], "citation_list")) != 1 || resource.HandleValues(addresses[1], "citation_list")[0] != citation.Str("handle") || resource.HandleValues(addresses[1], "note_list")[0] != note.Str("handle") {
		t.Fatal("native address insertion lost date or evidence", stored)
	}
	surnames := resource.List(stored.Obj("primary_name")["surname_list"])
	if len(surnames) != 2 || surnames[1].Str("surname") != "Second" || surnames[1]["primary"] != false || !reflect.DeepEqual(surnames[0], resource.List(before.Obj("primary_name")["surname_list"])[0]) {
		t.Fatal("native surname insertion lost original primary component", stored)
	}
	selected, _ := resource.ItemSelector(surnames[1])
	anchor, _ = resource.ItemSelector(surnames[0])
	s.command(t, "", "people", "move-item", handle, "--list", "primary_name.surname_list", "--select", selected, "--before", anchor)
	moved := resource.List(s.stored(t, resource.People, handle).Obj("primary_name")["surname_list"])
	if !reflect.DeepEqual(moved[0], surnames[1]) || !reflect.DeepEqual(moved[1], surnames[0]) {
		t.Fatal("native move changed component metadata", moved)
	}
	noOp := s.command(t, "", "people", "move-item", handle, "--list", "primary_name.surname_list", "--select", selected, "--before", anchor)
	if noOp.Str("outcome") != "unchanged" {
		t.Fatal("native repeated move was not a no-op", noOp)
	}
	// Reordering a referenced address must retain its exact evidence lists.
	selected, _ = resource.ItemSelector(addresses[1])
	anchor, _ = resource.ItemSelector(addresses[0])
	s.command(t, "", "people", "move-item", handle, "--list", "address_list", "--select", selected, "--before", anchor)
	moved = resource.List(s.stored(t, resource.People, handle)["address_list"])
	if !reflect.DeepEqual(moved[0], addresses[1]) || !reflect.DeepEqual(moved[1], addresses[0]) {
		t.Fatal("native move changed address evidence", moved)
	}
}
