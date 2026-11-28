package collection_test

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/rootsmagic"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestPeopleFiltersAlternateNamesAndKeepsPaginationExplicit(t *testing.T) {
	s, err := rootsmagic.Read(context.Background(), rootsmagicfake.New(t), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	options := collection.PeopleOptions{Page: 1, PageSize: 1}
	page, err := s.People(context.Background(), options)
	if err != nil || page.Total != 3 || page.Count != 1 || page.Complete || page.NextPage == nil || *page.NextPage != 2 {
		t.Fatalf("first page: %+v %v", page, err)
	}
	options.Search = "ALTERNATE"
	options.BirthYear = 1880
	page, err = s.People(context.Background(), options)
	if err != nil || page.Count != 1 || !page.Complete || page.Records[0].(collection.PersonSummary).Name != "Alice Example" {
		t.Fatalf("alternate/date filter: %+v %v", page, err)
	}
	options.Search = "ally"
	options.Full = true
	page, err = s.People(context.Background(), options)
	if err != nil || page.Count != 1 || page.Records[0].(collection.Record).Raw.String("UniqueID") != "snapshot-uuid-1" {
		t.Fatalf("nickname/full: %+v %v", page, err)
	}
	options = collection.PeopleOptions{Page: 1, PageSize: 1, All: true}
	page, err = s.People(context.Background(), options)
	if err != nil || page.Count != 3 || !page.Complete || page.Page != nil || page.NextPage != nil {
		t.Fatalf("all: %+v %v", page, err)
	}
	options = collection.PeopleOptions{Page: math.MaxInt, PageSize: math.MaxInt}
	page, err = s.People(context.Background(), options)
	if err != nil || page.Count != 0 || page.Complete {
		t.Fatalf("overflow/outside page: %+v %v", page, err)
	}
	options.All = true
	if _, err = s.People(context.Background(), options); err == nil {
		t.Fatal("--all with another page accepted")
	}
}

func TestShowKeepsEvidenceAndMediaOnTheirOwners(t *testing.T) {
	s, err := rootsmagic.Read(context.Background(), rootsmagicfake.New(t), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Show(context.Background(), "person:1", collection.ShowOptions{Include: collection.ShowSections})
	if err != nil {
		t.Fatal(err)
	}
	view := result.(collection.PersonView)
	if view.Citations == nil || len(view.Citations) != 0 || len(view.Media) != 1 {
		t.Fatal("citation scan flattened onto person")
	}
	name := view.Names[0]
	if len(name.Citations) != 1 || name.Parts.Given == "" {
		t.Fatal("name evidence or parts lost")
	}
	evidence := view.Events[0].Citations[0]
	if evidence.Media[0].Record.Ref != "media:40" || evidence.Metadata.Citation.Quality != 3 {
		t.Fatal("event citation association lost")
	}
	family := view.Families[0]
	if family.Membership != "child" || len(family.Members) != 3 || len(family.Citations) != 1 {
		t.Fatalf("family context lost: %+v", family)
	}
	minimal, err := s.Show(context.Background(), "person:1", collection.ShowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if minimal.(collection.PersonView).Families != nil {
		t.Fatal("unrequested sections included")
	}
	if _, err = s.Show(context.Background(), "family:5", collection.ShowOptions{}); err == nil {
		t.Fatal("wrong record type accepted")
	}
}

func TestNativeDateDecodingPreservesFlagsAndPartialDates(t *testing.T) {
	for _, test := range []struct {
		raw  string
		kind collection.DateKind
	}{
		{"", "empty"}, {".", "empty"}, {"Tabout 1880", "text"},
		{"D.+18800000..+00000000..", "components"},
		{"R--00440315.J+18801231..", "components"}, {"bad", "unrecognized"},
	} {
		d := collection.DecodeDate(test.raw)
		if d.Kind != test.kind || d.Raw != test.raw {
			t.Fatalf("date lost: %+v", d)
		}
	}
	d := collection.DecodeDate("D.+18800000..+00000000..")
	if d.First == nil || *d.First.Year != 1880 || d.First.Month != nil || d.First.Day != nil || d.Second.Year != nil {
		t.Fatalf("partial date made exact: %+v", d)
	}
	d = collection.DecodeDate("R--00440315.J+18801231..")
	if d.Modifier != "-" || d.First.Sign != "-" || d.First.Flags != ".J" || d.Second == nil || *d.Second.Year != 1880 {
		t.Fatal("range/calendar/sign codes lost")
	}
}

func TestPeopleYearFiltersUseNormalizedVitalDates(t *testing.T) {
	gedcom := func(raw string) *collection.Date {
		date := collection.DecodeGEDCOMDate(raw)
		return &date
	}
	components := collection.DecodeDate("D.+18800000..+00000000..")
	s := &collection.Snapshot{Records: []collection.Record{
		{Ref: "person:xml", Kind: "person", Label: "Gramps XML", Person: &collection.Person{Gender: "unknown"}},
		{Ref: "event:xml", Kind: "event", Label: "Birth", Event: &collection.Event{}, Date: &collection.Date{Raw: `<dateval val="1880-03-12"/>`, Kind: collection.DateKindGramps, Text: "1880-03-12"}},
		{Ref: "person:dual", Kind: "person", Label: "Dual year", Person: &collection.Person{Gender: "unknown"}},
		{Ref: "event:dual", Kind: "event", Label: "Birth", Event: &collection.Event{}, Date: gedcom("12 FEB 1700/01")},
		{Ref: "person:native", Kind: "person", Label: "Native components", Person: &collection.Person{Gender: "unknown"}},
		{Ref: "event:native", Kind: "event", Label: "Birth", Event: &collection.Event{}, Date: &components},
		{Ref: "event:baptism-year", Kind: "event", Label: "Death", Event: &collection.Event{}, Date: gedcom("1700")},
		{Ref: "event:primary", Kind: "event", Label: "Death", Event: &collection.Event{}, Date: gedcom("BET 1700/01 AND 1702")},
	}, Links: []collection.Link{
		{From: "person:xml", To: "event:xml", Kind: "event"},
		{From: "person:dual", To: "event:dual", Kind: "event"},
		{From: "person:native", To: "event:native", Kind: "event"},
		{From: "person:native", To: "event:baptism-year", Kind: "event"},
		{From: "person:native", To: "event:primary", Kind: "event", Event: &collection.EventLink{Role: "Primary", Preferred: true}},
	}}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		birth, death int
		want         string
	}{{1880, 0, "Gramps XML,Native components"}, {1701, 0, "Dual year"}, {1700, 0, ""}, {0, 1701, "Native components"}, {0, 1700, ""}} {
		page, err := s.People(t.Context(), collection.PeopleOptions{BirthYear: tc.birth, DeathYear: tc.death, Page: 1, PageSize: 10, All: true})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, record := range page.Records {
			names = append(names, record.(collection.PersonSummary).Name)
		}
		if got := strings.Join(names, ","); got != tc.want {
			t.Errorf("birth %d death %d matched %q, want %q", tc.birth, tc.death, got, tc.want)
		}
	}
}
