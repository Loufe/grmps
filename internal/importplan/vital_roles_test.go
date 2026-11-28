package importplan

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/readers"
)

func TestCollectionVitalDatesRespectParticipantRoles(t *testing.T) {
	for _, format := range []string{"gramps", "gedcom"} {
		t.Run(format, func(t *testing.T) {
			path := filepath.Join("testdata", "vital-roles."+format)
			s, err := readers.Read(t.Context(), path, collection.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !s.Complete {
				t.Fatal("fixture has unconverted content", s.Diagnostics)
			}
			assertParticipantVitalDates(t, s)
		})
	}
}

func assertParticipantVitalDates(t *testing.T, s *collection.Snapshot) {
	t.Helper()
	want := map[string][2]int{"Alice Example": {1880, 1950}, "Pat Example": {}, "Jo Example": {1840, 0}}
	events := map[string]int{"Alice Example": 2, "Pat Example": 2, "Jo Example": 3}
	for _, person := range s.Records {
		if person.Kind != "person" {
			continue
		}
		summary, hints := s.PersonSummary(&person), hintsForPerson(s, person)
		for i, date := range []*collection.Date{summary.Birth, summary.Death} {
			kind, year := []string{"birth", "death"}[i], 0
			if date != nil {
				year = date.Year()
			}
			if year != want[person.Label][i] || hints.years[kind] != want[person.Label][i] {
				t.Errorf("%s %s: summary year %d, matching year %d; want %d", person.Label, kind, year, hints.years[kind], want[person.Label][i])
			}
		}
		view, err := s.Show(t.Context(), person.Ref, collection.ShowOptions{Include: []string{"events"}})
		if shown, ok := view.(collection.PersonView); err != nil || !ok || len(shown.Events) != events[person.Label] {
			t.Fatalf("%s lost participant events: %v, %v", person.Label, view, err)
		}
	}
	for _, options := range []collection.PeopleOptions{{BirthYear: 1880}, {DeathYear: 1950}} {
		options.Page, options.PageSize, options.All = 1, 10, true
		page, err := s.People(t.Context(), options)
		if err != nil || page.Count != 1 || page.Records[0].(collection.PersonSummary).Name != "Alice Example" {
			t.Errorf("year filter included someone else's event: %+v, %v", page, err)
		}
	}
}
