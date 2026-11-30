package dates

import (
	"reflect"
	"testing"
)

func TestReadableDateVariantsRemainAccepted(t *testing.T) {
	// Acceptance is part of the expectation: a parser regression must not
	// silently remove a case from the round-trip checks.
	for _, text := range []string{
		"1700", "1700-02", "1700-02-11", "1700-08-20", "1700-00-11",
		"--02", "--02-11", "--00-11",
		"1699/1700 (Julian)", "1699/1700-02-11 (Julian)", "1699/1700-00-11 (Julian)",
		"1700-02-11 (Julian)", "5784-02-11 (Hebrew)", "0011-02-11 (French Republican)",
		"1300-02-11 (Persian)", "1250-02-11 (Islamic)", "1705-02-11 (Swedish)",
		"1700-02-11 (Mar1)", "1700-02-11 (Mar25)", "1700-02-11 (Sep1)",
		"1700-02-11 (5-1)", "1700-02-11 (3-25)", "1700-02-11 (12-31)",
		"1700-02-11 (2-29)", "1700-02-11 (1-1)",
		"before --02", "after 1700-00-11", "about 1699/1700 (Julian)",
		"from 1700-02", "to --02-11", "between --02 and --03", "from 1700-02 to 1701-02",
		"estimated before 1700-02-11 (Julian)", "calculated about 1700-02-11 (Julian, Mar25)",
		"estimated between 5784-02-11 and 5785-02-11 (Hebrew)",
		"calculated from 1699/1700-02-11 to 1700/1701-02-11 (Julian)",
	} {
		t.Run(text, func(t *testing.T) {
			date, err := ParseDate(text)
			if err != nil {
				t.Fatal(err)
			}
			if got := DateText(date); got != text {
				t.Fatalf("DateText = %q, want %q", got, text)
			}
			again, err := ParseDate(DateText(date))
			if err != nil || !reflect.DeepEqual(again, date) {
				t.Fatalf("round trip changed native date: got %v, want %v; %v", again, date, err)
			}
		})
	}
}
