package contract_test

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

func TestNativePlaceNamesLocationsAndEventLinks(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	parent := s.written(t, "", "places", "create", "--name", "Province", "--type", "State")
	place := s.written(t, "", "places", "create", "--name", "Town", "--language", "en", "--title", "Town, Province", "--type", "City", "--code", "ABC", "--link-add", `placeref_list={"ref":"`+parent.Str("gramps_id")+`","date":"after 1867"}`)
	handle := place.Str("handle")
	before := s.stored(t, resource.Places, handle)
	if before.Obj("name").Str("value") != "Town" || before.Obj("name").Str("lang") != "en" || before.Str("code") != "ABC" || resource.List(before["placeref_list"])[0].Str("ref") != parent.Str("handle") {
		t.Fatal("native place creation lost its name or enclosing place", before)
	}
	s.command(t, "", "places", "add-item", handle, "--list", "alt_names", "--set", "value=Historical town", "--set", "lang=fr", "--set", "date=before 1900")
	s.command(t, "", "places", "add-item", handle, "--list", "alt_loc", "--set", "city=Town", "--set", "county=District", "--set", "state=Province", "--set", "country=Country")
	stored := s.stored(t, resource.Places, handle)
	names, locations := resource.List(stored["alt_names"]), resource.List(stored["alt_loc"])
	if len(names) != 1 || names[0].Str("value") != "Historical town" || names[0].Str("lang") != "fr" || dates.DateText(names[0].Obj("date")) != "before 1900" || len(locations) != 1 || locations[0].Str("county") != "District" || !reflect.DeepEqual(before["placeref_list"], stored["placeref_list"]) {
		t.Fatal("native place insertion lost date, location or hierarchy", stored)
	}
	s.command(t, "", "places", "edit", handle, "--name", "New town", "--name-date", "after 1900")
	stored = s.stored(t, resource.Places, handle)
	if stored.Obj("name").Str("value") != "New town" || stored.Obj("name").Str("lang") != "en" || dates.DateText(stored.Obj("name").Obj("date")) != "after 1900" || !reflect.DeepEqual(resource.List(stored["alt_names"]), names) || !reflect.DeepEqual(resource.List(stored["alt_loc"]), locations) {
		t.Fatal("native name edit changed alternate locations or name metadata", stored)
	}
	event := s.written(t, "", "events", "create", "--type", "Residence", "--date", "1910", "--place", place.Str("gramps_id"))
	if s.stored(t, resource.Events, event.Str("handle")).Str("place") != handle {
		t.Fatal("event did not resolve its native place")
	}
	s.command(t, "", "places", "edit", handle, "--name-date", "")
	if dates.DateText(s.stored(t, resource.Places, handle).Obj("name").Obj("date")) != "" {
		t.Fatal("native name date did not clear")
	}
}
