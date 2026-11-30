package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

func TestAddAndMoveItemsPreserveSurroundingMetadataAndResolveEvidence(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "citations", `{"handle":"citation","gramps_id":"C1"}`)
	fake.SeedJSON(t, "notes", `{"handle":"note","gramps_id":"N1"}`)
	fake.SeedJSON(t, "people", `{"handle":"person","gramps_id":"I1","primary_name":{"first_name":"Maria","surname_list":[{"surname":"First","primary":true,"future":9007199254740993}]},"urls":[{"path":"old","future":9007199254740993}],"address_list":[{"city":"Old town","citation_list":["citation"],"note_list":["note"],"future":9007199254740993}],"future":"owner"}`)
	before := fake.Record(resource.People, "person")
	anchor, _ := resource.ItemSelector(resource.List(before["urls"])[0])
	preview := executeImport(t, base, "people", "add-item", "I1", "--list", "urls", "--set", "path=new", "--before", anchor, "--dry-run")
	if preview["dry_run"] != true || len(mutations(fake.Requests())) != 0 || !reflect.DeepEqual(before, fake.Record(resource.People, "person")) {
		t.Fatal("insertion preview wrote", preview)
	}
	executeImport(t, base, "people", "add-item", "I1", "--list", "urls", "--input", `{"path":"input","private":true}`, "--set", "path=new", "--before", anchor)
	urls := resource.List(fake.Record(resource.People, "person")["urls"])
	if len(urls) != 2 || urls[0].Str("path") != "new" || urls[0]["private"] != true || !reflect.DeepEqual(urls[1], resource.List(before["urls"])[0]) {
		t.Fatal("insertion changed surrounding URL or composition", urls)
	}
	executeImport(t, base, "people", "add-item", "I1", "--list", "address_list", "--input", `{"city":"New town","date":"about 1900","citation_list":["C1"],"note_list":["N1"]}`)
	executeImport(t, base, "people", "add-item", "I1", "--list", "primary_name.surname_list", "--set", "surname=Second", "--set", "primary=false")
	record := fake.Record(resource.People, "person")
	addresses := resource.List(record["address_list"])
	if len(addresses) != 2 || !reflect.DeepEqual(addresses[0], resource.List(before["address_list"])[0]) || addresses[1].Str("city") != "New town" || dates.DateText(addresses[1].Obj("date")) != "about 1900" || strings.Join(resource.HandleValues(addresses[1], "citation_list"), ",") != "citation" || strings.Join(resource.HandleValues(addresses[1], "note_list"), ",") != "note" {
		t.Fatal("address insertion lost native date, evidence or surrounding entries", addresses)
	}
	surnames := resource.List(record.Obj("primary_name")["surname_list"])
	selected, _ := resource.ItemSelector(surnames[1])
	first, _ := resource.ItemSelector(surnames[0])
	executeImport(t, base, "people", "move-item", "I1", "--list", "primary_name.surname_list", "--select", selected, "--before", first)
	moved := resource.List(fake.Record(resource.People, "person").Obj("primary_name")["surname_list"])
	if !reflect.DeepEqual(moved[0], surnames[1]) || !reflect.DeepEqual(moved[1], surnames[0]) || fake.Record(resource.People, "person").Str("future") != "owner" {
		t.Fatal("move reconstructed native surname metadata", moved, surnames)
	}
	start := len(fake.Requests())
	noOp := executeImport(t, base, "people", "move-item", "I1", "--list", "primary_name.surname_list", "--select", selected, "--before", first)
	if noOp.Str("outcome") != "unchanged" || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("already satisfied move dispatched a write", noOp)
	}
	// A foreign edit to the anchor invalidates its reviewed state.
	record = fake.Record(resource.People, "person")
	resource.List(record.Obj("primary_name")["surname_list"])[1]["prefix"] = "de"
	fake.Seed(t, "people", record)
	start = len(fake.Requests())
	if _, _, err := execute(t, "", append(base, "people", "move-item", "I1", "--list", "primary_name.surname_list", "--select", selected, "--after", first)...); err == nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("stale anchor dispatched a write", err)
	}
}

func TestItemOrderInvalidInputStopsBeforeAuthenticationAndHTTP(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	selector, _ := resource.ItemSelector(resource.Object{"surname": "Reviewed"})
	for _, args := range [][]string{
		{"places", "add-item", "P1", "--list", "alt_names", "--set", "lang=en"},
		{"places", "add-item", "P1", "--list", "alt_names", "--set", "value=   "},
		{"places", "add-item", "P1", "--list", "alt_names", "--input", `{"value":"Town","date":{"modifier":4}}`},
		{"places", "add-item", "P1", "--list", "alt_loc", "--input", `{}`},
		{"places", "add-item", "P1", "--list", "alt_loc", "--set", "city=   "},
		{"places", "add-item", "P1", "--list", "placeref_list", "--input", `{"ref":"P2"}`},
		{"people", "add-item", "I1", "--list", "urls", "--set", "private=true"},
		{"people", "add-item", "I1", "--list", "urls", "--set", "path=x", "--set", "prvate=true"},
		{"people", "add-item", "I1", "--list", "address_list", "--input", `{"city":"Town","date":{"modifier":0,"dateval":[1,1,1900,false,1,1,1901,false]}}`},
		{"people", "add-item", "I1", "--list", "address_list", "--input", `{"city":"Town","date":{"modifier":4}}`},
		{"people", "add-item", "I1", "--list", "primary_name.surname_list", "--set", "primary=true"},
		{"people", "add-item", "I1", "--list", "event_ref_list", "--input", `{"ref":"E1","role":"Primary"}`},
		{"families", "add-item", "F1", "--list", "child_ref_list", "--input", `{"ref":"I1"}`},
		{"people", "add-item", "I1", "--list", "urls", "--set", "path=x", "--before", "bad"},
		{"people", "move-item", "I1", "--list", "urls", "--select", selector},
		{"people", "move-item", "I1", "--list", "urls", "--select", selector, "--before", selector, "--after", selector},
		{"people", "move-item", "I1", "--list", "event_ref_list", "--select", selector, "--before", selector},
		{"families", "move-item", "F1", "--list", "child_ref_list", "--select", selector, "--before", selector},
	} {
		if _, _, err := execute(t, "", append(base, args...)...); err == nil || len(fake.Requests()) != 0 {
			t.Fatal("invalid item change contacted server", args, err, fake.Requests())
		}
	}
}

func TestPlaceNamesAndLocationsAppendWithoutLosingNativeMetadata(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "places", `{"handle":"place","gramps_id":"P1","name":{"value":"Town","lang":"en","future":9007199254740993},"alt_names":[{"value":"Old name","lang":"en","date":{"text":"Historic"},"future":9007199254740993}],"alt_loc":[{"city":"Town","parish":"Retained parish","future":9007199254740993}],"future":"owner"}`)
	before := fake.Record(resource.Places, "place")
	anchor, _ := resource.ItemSelector(resource.List(before["alt_names"])[0])
	preview := executeImport(t, base, "places", "add-item", "P1", "--list", "alt_names", "--set", "value=French name", "--set", "lang=fr", "--set", "date=before 1900", "--before", anchor, "--dry-run")
	if preview["dry_run"] != true || len(mutations(fake.Requests())) != 0 {
		t.Fatal("alternate name preview wrote", preview)
	}
	executeImport(t, base, "places", "add-item", "P1", "--list", "alt_names", "--set", "value=French name", "--set", "lang=fr", "--set", "date=before 1900", "--before", anchor)
	executeImport(t, base, "places", "add-item", "P1", "--list", "alt_loc", "--set", "city=Town", "--set", "county=District", "--set", "state=Province", "--set", "country=Country")
	stored := fake.Record(resource.Places, "place")
	names, locations := resource.List(stored["alt_names"]), resource.List(stored["alt_loc"])
	if len(names) != 2 || names[0].Str("value") != "French name" || names[0].Str("lang") != "fr" || dates.DateText(names[0].Obj("date")) != "before 1900" || !reflect.DeepEqual(names[1], resource.List(before["alt_names"])[0]) {
		t.Fatal("alternate name lost historical date or surrounding metadata", names)
	}
	if len(locations) != 2 || locations[1].Str("county") != "District" || locations[1].Str("country") != "Country" || !reflect.DeepEqual(locations[0], resource.List(before["alt_loc"])[0]) || !reflect.DeepEqual(stored.Obj("name"), before.Obj("name")) || stored.Str("future") != "owner" {
		t.Fatal("alternate location changed retained place state", stored)
	}
	assertViewText(t, base, []string{"places", "items", "P1", "--list", "alt_loc"},
		[]string{"place P1", "alt loc (2)", "Retained parish, Town", "Town, District, Province, Country"})
}
