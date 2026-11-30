package dates

import (
	"encoding/json"
	"testing"
)

func TestIntervalDayWithoutMonth(t *testing.T) {
	for _, test := range []struct {
		input, first, last string
	}{
		{"1900-00-29", "1900-01-29", "1900-12-29"},
		{"1900-00-30", "1900-01-30", "1900-12-30"},
		{"1900-00-31", "1900-01-31", "1900-12-31"},
		{"1904-00-29", "1904-01-29", "1904-12-29"},
		{"1900-00-31 (Julian)", "1900-01-31 (Julian)", "1900-12-31 (Julian)"},
		{"1250-00-30 (Islamic)", "1250-01-30 (Islamic)", "1250-11-30 (Islamic)"},
		{"0012-00-30 (French Republican)", "0012-01-30 (French Republican)", "0012-12-30 (French Republican)"},
		{"between 1900-00-31 and 1901-00-30", "1900-01-31", "1901-12-30"},
	} {
		t.Run(test.input, func(t *testing.T) {
			date, err := ParseDate(test.input)
			if err != nil {
				t.Fatal(err)
			}
			first, err := ParseDate(test.first)
			if err != nil {
				t.Fatal(err)
			}
			last, err := ParseDate(test.last)
			if err != nil {
				t.Fatal(err)
			}
			wantLow, _, _ := Interval(first)
			_, wantHigh, _ := Interval(last)
			if low, high, known := Interval(date); !known || low != wantLow || high != wantHigh {
				t.Fatalf("Interval(%q) = (%d, %d, %t), want (%d, %d, true)", test.input, low, high, known, wantLow, wantHigh)
			}
			if got := DateText(date); got != test.input {
				t.Fatalf("date precision changed: %q, want %q", got, test.input)
			}
		})
	}
}

func TestIntervalUnresolvableDay(t *testing.T) {
	for _, test := range []struct {
		name             string
		day, month, year json.Number
	}{
		{"impossible day without month", "32", "0", "1900"},
		{"invalid known month", "31", "4", "1900"},
		{"unknown year", "31", "0", "0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			date := map[string]any{"dateval": []any{test.day, test.month, test.year, false}}
			if low, high, known := Interval(date); known {
				t.Fatalf("unresolvable date has interval (%d, %d)", low, high)
			}
		})
	}
}
