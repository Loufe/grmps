package contract_test

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeCalculationsAndResearcherContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Native estimate")
	birth := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1850-01-01", "--to", "person:"+person.Str("handle"), "--primary", "birth")
	death := s.written(t, "", "events", "create", "--type", "Death", "--date", "1900-01-01", "--to", "person:"+person.Str("handle"), "--primary", "death")
	before := s.stored(t, resource.People, person.Str("handle"))
	living := s.command(t, "", "people", "living", person.Str("gramps_id"), "--max-age-probably-alive", "110")
	if living["estimate"] != true || living.Obj("result")["living"] != false {
		t.Fatal("native living calculation differs", living)
	}
	dates := s.command(t, "", "people", "estimated-dates", person.Str("gramps_id"), "--locale", "en")
	if dates["estimate"] != true || dates.Obj("result").Str("birth") == "" || dates.Obj("result").Str("death") == "" {
		t.Fatal("native date estimates omitted", dates)
	}
	span := s.command(t, "", "events", "span", birth.Str("gramps_id"), death.Str("gramps_id"), "--precision", "3", "--as-age=false", "--locale", "en")
	if span.Obj("result").Str("span") == "" || span.Obj("from").Str("handle") != birth.Str("handle") {
		t.Fatal("native span omitted or subjects reversed", span)
	}
	if !reflect.DeepEqual(before, s.stored(t, resource.People, person.Str("handle"))) {
		t.Fatal("calculation wrote the person")
	}
	facts := s.command(t, "", "statistics", "--person-filter", "Ancestors", "--for-person", person.Str("gramps_id"), "--rank", "2", "--exclude-private", "--living", "ExcludeAll")
	if facts["complete"] != true || len(resource.List(facts["facts"])) == 0 || facts.Obj("anchor").Str("handle") != person.Str("handle") {
		t.Fatal("native filtered statistics incomplete", facts)
	}
	original := s.command(t, "", "researcher", "get")
	for _, invalid := range []string{`{"unknown":"value"}`, `{"name":4}`, `{"email":null}`} {
		s.refusedByServer(t, "", 422, "researcher", "edit", "--input", invalid)
	}
	patch := `{"name":"Synthetic researcher","email":"contract@example.invalid","street":"Example street"}`
	preview := s.command(t, "", "researcher", "edit", "--input", patch, "--dry-run")
	if !reflect.DeepEqual(original, s.command(t, "", "researcher", "get")) {
		t.Fatal("researcher preview wrote metadata")
	}
	result := s.command(t, "", "researcher", "edit", "--input", patch, "--expect", preview.Str("review_hash"))
	stored := s.command(t, "", "researcher", "get")
	if result["verified"] != true || stored.Str("name") != "Synthetic researcher" || stored.Str("street") != "Example street" {
		t.Fatal("native researcher write unverified", result, stored)
	}
	if noop := s.confirmed(t, "", "researcher", "edit", "--input", patch); noop.Str("outcome") != "unchanged" {
		t.Fatal("researcher no-op sent an update", noop)
	}
	s.confirmed(t, "", "researcher", "edit", "--input", `{"email":""}`)
	cleared := s.command(t, "", "researcher", "get")
	if cleared.Str("email") != "" || cleared.Str("name") != stored.Str("name") || cleared.Str("street") != stored.Str("street") {
		t.Fatal("clearing one researcher field lost unrelated metadata", cleared)
	}
}
