package resource

import (
	"testing"

	"github.com/Loufe/grmps/internal/dates"
)

func TestTimelineDateIntervalsPreservePrecisionModifiersAndCalendars(t *testing.T) {
	for _, test := range []struct {
		date, dates string
		want        bool
	}{
		{"1880", "1880/6/1-1880/6/30", true},
		{"about 1880", "1880/6/1-1880/6/30", true},
		{"between 1879 and 1885", "1881/1/1-1881/12/31", true},
		{"before 1880", "1879/1/1-1879/12/31", true},
		{"before 1880", "1880/1/1-", false},
		{"after 1880", "1881/1/1-", true},
		{"after 1880", "-1880/12/31", false},
		{"1900-01-01 (Julian)", "1900/1/13-1900/1/13", true},
		{"1900-01-01 (Julian)", "1900/1/1-1900/1/1", false},
		{"1900-00-31", "1900/1/31-1900/1/31", true},
		{"1900-00-31", "1900/12/31-1900/12/31", true},
		{"1900-00-31", "1901/1/1-", false},
		{"before 1900-00-31", "1900/1/1-1900/1/30", true},
		{"after 1900-00-31", "1901/1/1-", true},
		{"text:Early life", "1800/1/1-1900/1/1", false},
	} {
		t.Run(test.date+test.dates, func(t *testing.T) {
			date, err := dates.ParseDate(test.date)
			if err != nil {
				t.Fatal(err)
			}
			filter := TimelineFilter{Dates: test.dates}
			if err := filter.Validate(); err != nil {
				t.Fatal(err)
			}
			if result := filter.Selector()(Object{"type": "Birth", "date": date}); result != test.want {
				t.Fatal("date interval changed", test, result)
			}
		})
	}
	for _, dates := range []string{"1880/2/31-", "1881/1/1-1880/1/1", "1880-1885", "-", "1800/*/*-"} {
		if (TimelineFilter{Dates: dates}).Validate() == nil {
			t.Fatal("invalid date filter accepted", dates)
		}
	}
	filter := TimelineFilter{Classes: []string{"family", "travel"}, Events: []string{"Census"}}
	for kind, want := range map[string]bool{"Birth": false, "Marriage License": true, "Naturalization": true, "Census": true, "Occupation": false} {
		if filter.Selects(kind) != want {
			t.Fatal("category union changed", kind)
		}
	}
}
