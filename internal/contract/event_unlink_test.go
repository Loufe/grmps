package contract_test

import (
	"fmt"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestEventRemovalContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Event removal subject")
	birth := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1880")
	s.command(t, "", "events", "attach", birth.Str("handle"), "--to", "person:"+person.Str("handle"), "--role", "Witness")
	s.command(t, "", "events", "attach", birth.Str("handle"), "--to", "person:"+person.Str("handle"), "--primary", "birth")
	death := s.written(t, "", "events", "create", "--type", "Death", "--date", "1950", "--to", "person:"+person.Str("handle"), "--primary", "death")
	s.command(t, "", "events", "detach", birth.Str("handle"), "--from", "person:"+person.Str("handle"), "--role", "Witness")
	current := s.stored(t, resource.People, person.Str("handle"))
	if current.Str("birth_ref_index") != "0" || current.Str("death_ref_index") != "1" {
		t.Fatal("native indexes not remapped", current)
	}
	s.command(t, "", "people", "detach-event", person.Str("handle"), "--event", birth.Str("handle"), "--clear-primary")
	current = s.stored(t, resource.People, person.Str("handle"))
	if current.Str("birth_ref_index") != "-1" || current.Str("death_ref_index") != "0" || len(resource.List(current["event_ref_list"])) != 1 {
		t.Fatal("native primary removal failed", current)
	}
	s.stored(t, resource.Events, birth.Str("handle"))
	s.command(t, "", "people", "clear-primary", person.Str("handle"), "--primary", "death")
	current = s.stored(t, resource.People, person.Str("handle"))
	if current.Str("death_ref_index") != "-1" || resource.List(current["event_ref_list"])[0].Str("ref") != death.Str("handle") {
		t.Fatal("clearing destroyed event reference", current)
	}
	repeat := s.command(t, "", "people", "clear-primary", person.Str("handle"), "--primary", "death")
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("repeat clear not a no-op", repeat)
	}
	s.command(t, "", "people", "edit", person.Str("handle"), "--given", "Corrected subject")
	if s.stored(t, resource.People, person.Str("handle")).Str("death_ref_index") != "-1" {
		t.Fatal("later research edit restored cleared death")
	}
	claims := s.written(t, "", "people", "create", "--given", "Competing birth claims")
	first := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1880", "--to", "person:"+claims.Str("handle"), "--primary", "birth")
	alternate := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1881", "--to", "person:"+claims.Str("handle"))
	s.command(t, "", "people", "detach-event", claims.Str("handle"), "--event", first.Str("handle"), "--clear-primary")
	retained := s.stored(t, resource.People, claims.Str("handle"))
	refs := resource.List(retained["event_ref_list"])
	if retained.Str("birth_ref_index") != "-1" || len(refs) != 1 || refs[0].Str("ref") != alternate.Str("handle") || refs[0].Str("role") != "Unknown" {
		t.Fatal("alternate automatically promoted or lost", retained)
	}
	source := s.written(t, "", "sources", "create", "--title", "Birth register")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "3")
	rows := resource.List(s.command(t, "", "people", "items", claims.Str("handle"), "--list", "event_ref_list")["records"])
	s.command(t, "", "people", "edit-item", claims.Str("handle"), "--list", "event_ref_list", "--select", rows[0].Str("selector"), "--add", "citation_list="+citation.Str("gramps_id"))
	s.command(t, "", "people", "attach-event", claims.Str("handle"), "--event", alternate.Str("handle"), "--primary", "birth")
	promoted := s.stored(t, resource.People, claims.Str("handle"))
	refs = resource.List(promoted["event_ref_list"])
	if promoted.Str("birth_ref_index") != "0" || len(refs) != 1 || refs[0].Str("role") != "Primary" || fmt.Sprint(refs[0]["citation_list"]) != "["+citation.Str("handle")+"]" {
		t.Fatal("selecting a demoted birth did not promote its reference with its citation", promoted)
	}
	family := s.written(t, "", "families", "create")
	familyTarget := "family:" + family.Str("handle")
	s.command(t, "", "events", "attach", birth.Str("handle"), "--to", familyTarget)
	report := s.command(t, "", "events", "attach", birth.Str("handle"), "--to", familyTarget, "--role", "Primary")
	warnings := resource.List(report["warnings"])
	if report["verified"] != true || len(warnings) != 1 || warnings[0].Str("code") != resource.FamilyEventLinkRepeated || warnings[0].Str("event_handle") != birth.Str("handle") {
		t.Fatal("verified native write omitted the repeated family event warning", report)
	}
	s.command(t, "", "events", "detach", birth.Str("handle"), "--from", familyTarget, "--role", "Primary")
	refs = resource.List(s.stored(t, resource.Families, family.Str("handle"))["event_ref_list"])
	if len(refs) != 1 || refs[0].Str("role") != "Family" {
		t.Fatal("default attach or role-specific detach changed the retained family reference", refs)
	}
	s.command(t, "", "events", "detach", birth.Str("handle"), "--from", familyTarget, "--role", "Family")
	if len(resource.List(s.stored(t, resource.Families, family.Str("handle"))["event_ref_list"])) != 0 {
		t.Fatal("family event not detached")
	}
	review := s.command(t, "", "events", "delete", birth.Str("handle"), "--dry-run")
	if review["can_apply"] != true {
		t.Fatal("detached event has stale native backlinks", review)
	}
}
