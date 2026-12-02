package contract_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

func TestCalendarTimelineContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Calendar subject")
	inputs := []string{"2000-01-01", "1900-02-29 (Julian)", "5784-07-01 (Hebrew)", "0012-03-15 (French Republican)", "1300-01-15 (Persian)", "1250-01-15 (Islamic)", "1712-02-30 (Swedish)", "1731/32-02-11", "estimated between 1735 and 1736 (Julian)"}
	expected := map[string]resource.Object{}
	for _, input := range inputs {
		date, err := dates.ParseDate(input)
		if err != nil {
			t.Fatal(err)
		}
		created := s.written(t, "", "events", "create", "--type", "Residence", "--date", input, "--to", "person:"+person.Str("handle"))
		expected[created.Str("handle")] = date
	}
	timeline := s.command(t, "", "people", "timeline", person.Str("handle"), "--native-dates")
	entries := resource.List(timeline["records"])
	if len(entries) != len(inputs) {
		t.Fatal("timeline omitted calendar events", timeline)
	}
	for _, entry := range entries {
		date := entry.Obj("date_native")
		want := expected[entry.Str("handle")]
		if entry.Str("date") == "" || dates.DateText(date) != dates.DateText(want) || date.Str("sortval") != want.Str("sortval") {
			t.Fatal("timeline omitted display or original date structure", entry, want)
		}
	}
	dual := entries[0].Str("handle")
	s.command(t, "", "events", "edit", dual, "--set", "date=1735-04-10 (Julian, Mar25)")
	stored := s.stored(t, resource.Events, dual).Obj("date")
	if stored.Str("sortval") != "2354866" || stored.Str("calendar") != "1" || stored.Str("newyear") != "2" {
		t.Fatal("native update lost new-year convention", stored)
	}
}

// TestNativeCustomNewYearIsRefused documents that the pinned date schema
// types newyear as an integer, so only coded new years can be written and a
// custom [month, day] one is a 400, which the CLI leaves to the server. A
// failure means upstream accepts custom new-year days; review internal/dates
// and the custom-new-year server gap.
func TestNativeCustomNewYearIsRefused(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	event := func(newyear string) error {
		t.Helper()
		body := `{"date":{"_class":"Date","calendar":0,"modifier":0,"quality":0,"dateval":[10,4,1735,false],"text":"","sortval":0,"newyear":` + newyear + `}}`
		_, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "events/", Body: []byte(body)})
		return err
	}
	if err := event("2"); err != nil {
		t.Fatal("coded new year refused", err)
	}
	var refused *gramps.APIError
	if err := event("[3,25]"); !errors.As(err, &refused) || refused.StatusCode != http.StatusBadRequest {
		t.Fatal("pinned API no longer refuses a custom new year", err)
	}
}
