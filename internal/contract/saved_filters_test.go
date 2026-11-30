package contract_test

import (
	"fmt"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeSavedFilterCRUDContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Selected")
	s.command(t, "", "people", "create", "--given", "Other")
	pass := s.command(t, "", "people", "list", "--all", "--filter-rules", `{"rules":[{"name":"MatchesQuery","values":["handle != 'filter-revision' or handle == 'filter-revision'"]}]}`)
	if pass.Str("count") != "2" {
		t.Fatal("cache revision predicate must retain every native record", pass)
	}
	rules := fmt.Sprintf(`{"rules":[{"name":"MatchIdOf","values":[%q]}]}`, person.Str("gramps_id"))
	created := s.confirmed(t, "", "filters", "create", "person", "Selected people", "--filter-rules", rules, "--comment", "Research selection")
	if created.Str("outcome") != "created" || created["verified"] != true || created.Obj("result").Obj("filter").Str("comment") != "Research selection" {
		t.Fatal("native create not verified", created)
	}
	selected := s.command(t, "", "people", "list", "--filter", "Selected people", "--all")
	if selected.Str("count") != "1" || resource.List(selected["records"])[0].Str("handle") != person.Str("handle") {
		t.Fatal("saved filter does not work in native reads", selected)
	}
	if result := s.confirmed(t, "", "filters", "create", "people", "Selected people", "--filter-rules", rules); result.Str("outcome") != "unchanged" {
		t.Fatal("native repeat create not a no-op", result)
	}
	preview := s.command(t, "", "filters", "edit", "people", "Selected people", "--invert", "--dry-run")
	edited := s.command(t, "", "filters", "edit", "people", "Selected people", "--invert", "--expect", preview.Str("review_hash"), "--result", "record")
	if edited["invert"] != true || edited.Str("comment") != "Research selection" || resource.List(edited["rules"])[0].Str("name") != "MatchIdOf" {
		t.Fatal("native edit lost unspecified fields", edited)
	}
	// Repeating the identical command must observe the edited filter even
	// though the native collection cache omits filter-file modification time.
	selected = s.command(t, "", "people", "list", "--filter", "Selected people", "--all")
	if selected.Str("count") != "1" || resource.List(selected["records"])[0].Str("handle") == person.Str("handle") {
		t.Fatal("native invert edit did not affect results", selected)
	}
	s.confirmed(t, "", "filters", "create", "people", "Dependent", "--filter-rules", `{"rules":[{"name":"MatchesFilter","values":["Selected people"]}]}`)
	dependent := s.command(t, "", "people", "list", "--filter", "Dependent", "--all")
	if dependent.Str("count") != "1" || resource.List(dependent["records"])[0].Str("handle") == person.Str("handle") {
		t.Fatal("native dependent filter has wrong initial result", dependent)
	}
	s.confirmed(t, "", "filters", "edit", "people", "Selected people", "--invert=false")
	dependent = s.command(t, "", "people", "list", "--filter", "Dependent", "--all")
	if dependent.Str("count") != "1" || resource.List(dependent["records"])[0].Str("handle") != person.Str("handle") {
		t.Fatal("cached dependent filter ignored referenced-filter change", dependent)
	}
	preview = s.command(t, "", "filters", "delete", "people", "Selected people", "--cascade", "--dry-run")
	if len(resource.List(preview["removed"])) != 2 || preview["can_apply"] != true {
		t.Fatal("native cascade preview wrong", preview)
	}
	deleted := s.command(t, "", "filters", "delete", "people", "Selected people", "--cascade", "--expect", preview.Str("review_hash"))
	if deleted.Str("outcome") != "deleted" || deleted["verified"] != true || len(resource.List(deleted["affected"])) != 2 {
		t.Fatal("native cascade did not verify every deletion", deleted)
	}
	if repeat := s.confirmed(t, "", "filters", "delete", "people", "Selected people"); repeat.Str("outcome") != "unchanged" {
		t.Fatal("native repeat delete not a no-op", repeat)
	}
}
