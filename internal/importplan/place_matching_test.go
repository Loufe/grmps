package importplan

import (
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func hierarchySnapshot(t *testing.T) *collection.Snapshot {
	t.Helper()
	s := &collection.Snapshot{Records: []collection.Record{
		{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}}, {Ref: "event:1", Kind: "event", Label: "Birth", Event: &collection.Event{}},
		{Ref: "place:town", Kind: "place", Label: "Town, North, Exampleland", Place: &collection.Place{Name: "Old Town", Latitude: "51.25", Longitude: "-1.5"}},
		{Ref: "place:county", Kind: "place", Label: "Northern", Place: &collection.Place{Name: "Northern"}}, {Ref: "place:country", Kind: "place", Label: "Exampleland", Place: &collection.Place{Name: "Exampleland"}},
	}, Links: []collection.Link{
		{From: "person:1", To: "event:1", Kind: "event"}, {From: "event:1", To: "place:town", Kind: "place"},
		{From: "place:town", To: "place:county", Kind: "parent_place"}, {From: "place:county", To: "place:country", Kind: "parent_place"},
	}}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSupportingPlaceCandidatesCompareEnclosingNames(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "places", `{"handle":"country","name":{"value":"Exampleland"}}`)
	fake.SeedJSON(t, "places", `{"handle":"north","name":{"value":"North"},"alt_names":[{"value":"Northern"}],"placeref_list":[{"ref":"country","date":{"dateval":[0,0,1900,false]}}]}`)
	fake.SeedJSON(t, "places", `{"handle":"south","name":{"value":"South"},"placeref_list":[{"ref":"country"}]}`)
	fake.SeedJSON(t, "places", `{"handle":"town","name":{"value":"Town"},"alt_names":[{"value":"Old Town"}],"placeref_list":[{"ref":"north"}]}`)
	fake.SeedJSON(t, "places", `{"handle":"wrong-county","name":{"value":"Old Town"},"placeref_list":[{"ref":"south"}]}`)
	fake.SeedJSON(t, "places", `{"handle":"flat","name":{"value":"Old Town"}}`)
	s := hierarchySnapshot(t)
	selection, err := selectSupporting(t.Context(), fake.Client(), s, []Match{{Source: "place:town", Kind: "place", Action: "create"}}, map[string]Match{}, "place")
	if err != nil || !slices.Equal(selection.handles, []string{"town"}) || !slices.Contains(selection.selected["town"]["place:town"], "enclosing place names agree") {
		t.Fatal("hierarchy candidates lost or conflated equal town names", selection, err)
	}
	if selection.incoming["place:town"] == nil {
		t.Fatal("candidate lost its incoming evidence context")
	}
	// Candidate agreement still requires the existing explicit identity choice.
	mapping := Mapping{Records: []Match{{Source: "place:town", Kind: "place", Action: "create"}}}
	if err := reviewSupportingCreation(mapping, map[string][]SupportingCandidate{"place:town": {{Handle: "town"}}}); err == nil {
		t.Fatal("hierarchy agreement silently approved identity reuse")
	}
}

func TestPlacePreparationUsesNativeNamesCoordinatesAndParents(t *testing.T) {
	s := hierarchySnapshot(t)
	p := planner{s: s, aliases: map[string]string{"place:county": "@county"}}
	record, _ := s.Get("place:town")
	op, err := p.declareRecord(t.Context(), *record, &Match{Action: "create"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := resource.Encode(op.Input)
	if err != nil {
		t.Fatal(err)
	}
	var native resource.Object
	if err := jsoninput.Decode(encoded, &native); err != nil {
		t.Fatal(err)
	}
	if native.Obj("name").Str("value") != "Old Town" || native.Str("lat") != "51.25" || native.Str("long") != "-1.5" || resource.List(native["placeref_list"])[0].Str("ref") != "@county" {
		t.Fatal("native place conversion lost data", native)
	}
}

func TestPersonPlaceHintsCompareNativeAndAlternateNames(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "places", `{"handle":"town","title":"","name":{"value":"Town"},"alt_names":[{"value":"Old Town"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"birth","type":"Birth","place":"town"}`)
	fake.SeedJSON(t, "people", `{"handle":"person","primary_name":{"first_name":"Alex"},"event_ref_list":[{"ref":"birth"}],"birth_ref_index":0,"death_ref_index":-1}`)
	s := hierarchySnapshot(t)
	person, _ := s.Get("person:1")
	hints := hintsForPerson(s, *person)
	if !slices.Contains(hints.places, normalized("Old Town")) {
		t.Fatal("source hint used the full display label instead of its place name", hints)
	}
	mapping := Mapping{Records: []Match{{Source: "person:1", Kind: "person", Candidates: []Candidate{{Handle: "person"}}}}}
	if err := enrichCandidates(t.Context(), resource.NewLookup(fake.Client()), fake.Client(), &mapping, map[string]personHints{"person:1": hints}, []resource.Object{fake.Record(resource.People, "person")}); err != nil {
		t.Fatal(err)
	}
	candidate := mapping.Records[0].Candidates[0]
	if !slices.Contains(candidate.Reasons, "place agrees") || !slices.Equal(candidate.Places, []string{"Town"}) {
		t.Fatal("empty native title hid place name agreement", candidate)
	}
}
