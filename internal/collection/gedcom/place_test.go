package gedcom

import (
	"testing"
)

func TestPlaceHierarchiesShareNamesAndRetainEveryOccurrence(t *testing.T) {
	s := integrationRead(t, "7.0", `0 @I1@ INDI
1 NAME Alex /Example/
1 BIRT
2 PLAC Town, North, Exampleland
3 MAP
4 LATI N51.25
4 LONG W1.5
3 NOTE First place evidence
0 @I2@ INDI
1 NAME Unselected /Example/
1 BIRT
2 PLAC town, north, Exampleland
3 MAP
4 LATI N51.250
4 LONG W1.500
3 NOTE Second place evidence
3 _CUSTOM Preserve this qualification
0 @I3@ INDI
1 NAME Another /Example/
1 BIRT
2 PLAC Town, South, Exampleland
`)
	first := integrationLinked(t, s, "person:@I1@", "event")
	second := integrationLinked(t, s, "person:@I2@", "event")
	third := integrationLinked(t, s, "person:@I3@", "event")
	town := integrationLinked(t, s, first.Ref, "place")
	if integrationLinked(t, s, second.Ref, "place").Ref != town.Ref || integrationLinked(t, s, third.Ref, "place").Ref == town.Ref {
		t.Fatal("place identity did not include its enclosing jurisdictions")
	}
	county := integrationLinked(t, s, town.Ref, "parent_place")
	country := integrationLinked(t, s, county.Ref, "parent_place")
	if town.Label != "Town" || county.Label != "North" || country.Label != "Exampleland" || town.Place.Name != "Town" || town.Place.Latitude != "51.25" || town.Place.Longitude != "-1.5" {
		t.Fatal("native place names, hierarchy or coordinates lost", town, county, country)
	}
	count, notes := 0, 0
	for _, record := range s.Records {
		if record.Kind == "place" {
			count++
		}
	}
	for _, link := range s.Outgoing(town.Ref) {
		if link.Kind == "note" {
			notes++
		}
	}
	if count != 5 || notes != 2 {
		t.Fatal("shared places lost occurrence evidence", count, notes)
	}
	if s.Complete {
		t.Fatal("unknown place qualification silently dropped")
	}
}

func TestPlaceCoordinatesValidateAndKeepConflictsExplicit(t *testing.T) {
	for _, tc := range []struct{ lat, lon, wantLat, wantLon string }{
		{"N90", "E180", "90", "-180"}, {"S12.50", "W45.25", "-12.50", "-45.25"}, {"-10.25", "+20.5", "-10.25", "20.5"}, {"S0", "W0", "0", "0"},
		{"N12.1234567890123456789", "E45.0000000000000000001", "12.1234567890123456789", "45.0000000000000000001"},
		{"N91", "E0", "", ""}, {"N0", "W181", "", ""}, {"E10", "E20", "", ""}, {"N-10", "E20", "", ""}, {"NaN", "E20", "", ""}, {"N0x1p2", "E20", "", ""}, {"N10", "", "", ""}, {"+-0", "E20", "", ""},
	} {
		t.Run(tc.lat+"/"+tc.lon, func(t *testing.T) {
			s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 BIRT\n2 PLAC Town\n3 MAP\n4 LATI "+tc.lat+"\n4 LONG "+tc.lon+"\n")
			event := integrationLinked(t, s, "person:@I1@", "event")
			place := integrationLinked(t, s, event.Ref, "place")
			if place.Place.Latitude != tc.wantLat || place.Place.Longitude != tc.wantLon || s.Complete != (tc.wantLat != "") {
				t.Fatal("invalid or lost coordinates", place.Place, s.Diagnostics)
			}
		})
	}
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 BIRT\n2 PLAC Town\n3 MAP\n4 LATI N10\n4 LONG E20\n1 RESI\n2 PLAC Town\n3 MAP\n4 LATI N11\n4 LONG E20\n1 DEAT\n2 PLAC Town\n3 MAP\n4 LATI N10\n4 LONG E20\n")
	conflicts := 0
	for _, diagnostic := range s.Diagnostics {
		if diagnostic.Code == "place_coordinates_conflict" {
			conflicts++
		}
	}
	for _, place := range s.Records {
		if place.Kind == "place" && (place.Place.Latitude != "" || place.Place.Longitude != "") {
			t.Fatal("conflicting coordinates were silently selected", place.Place)
		}
	}
	if conflicts != 1 || s.Complete {
		t.Fatal("coordinate conflict was not retained for review", s.Diagnostics)
	}
}

func TestEmptyJurisdictionsRemainExplicit(t *testing.T) {
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 BIRT\n2 PLAC Town, , Exampleland\n1 DEAT\n2 PLAC Town, Exampleland\n")
	if s.Complete {
		t.Fatal("missing jurisdiction silently accepted")
	}
	places := 0
	for _, record := range s.Records {
		if record.Kind == "place" {
			places++
			if record.Label == "" {
				t.Fatal("missing jurisdiction became a fabricated place")
			}
		}
	}
	if places != 3 {
		t.Fatal("missing jurisdiction was conflated with a complete hierarchy", places)
	}
}
