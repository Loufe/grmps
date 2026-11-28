package gedcomdate

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestGEDCOMRangesAcceptContainingEndPeriods(t *testing.T) {
	for _, raw := range []string{"BET DEC 1900 AND 1900", "FROM 31 DEC 1900 TO 1900", "BET 29 FEB 2000 AND FEB 2000"} {
		date, err := Parse(raw)
		if err != nil || date.Raw != raw || date.First == nil || date.Second == nil || date.Second.Day != nil {
			t.Fatal("range rejected or end precision changed", date, err)
		}
	}
	for _, raw := range []string{"BET 1 MAR 2000 AND FEB 2000", "BET JAN 1901 AND 1900", "BET 29 FEB 1900 AND 1900"} {
		if _, err := Parse(raw); err == nil {
			t.Fatal("invalid range accepted", raw)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, raw := range []string{"", "1 JAN 1900", "BET 1900 AND 1902", "FROM 31 DEC 1900 TO 1900", "(early childhood)", "@#DJULIAN@ 1 JAN 1750", "21 FEB 1699/00", "HEBREW ADS 5783", "FRENCH_R 6 COMP 3", "INT 1850 (interpreted)", "44 BCE", "29 FEB 1900", "\xff"} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 256<<10 {
			t.Skip()
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		date, _ := Parse(raw)
		runtime.ReadMemStats(&after)
		if allocated, limit := after.TotalAlloc-before.TotalAlloc, uint64(64*len(raw)+64<<10); allocated > limit {
			t.Fatalf("date parser allocated %d bytes for %d input bytes (limit %d)", allocated, len(raw), limit)
		}
		if date.Raw != raw {
			t.Fatal("date parser lost the original expression")
		}
		runtime.KeepAlive(date)
	})
}

func TestParseCalendarsErasAndDualYears(t *testing.T) {
	for _, tc := range []struct {
		raw, calendar, sign string
		year, month, day    int
		dual                bool
	}{
		{"44 BCE", "Gregorian", "-", 44, 0, 0, false},
		{"15 MAR 44 B.C.", "Gregorian", "-", 44, 3, 15, false},
		{"21 FEB 1699/00", "Julian", "+", 1699, 2, 21, true},
		{"1648/9", "Julian", "+", 1648, 0, 0, true},
		{"1739/0", "Julian", "+", 1739, 0, 0, true},
		{"1739/1740", "Julian", "+", 1739, 0, 0, true},
		{"@#DJULIAN@ 29 FEB 1700", "Julian", "+", 1700, 2, 29, false},
		{"JULIAN 1750", "Julian", "+", 1750, 0, 0, false},
		{"@#DHEBREW@ 1 TSH 5784", "Hebrew", "+", 5784, 1, 1, false},
		{"HEBREW ADS 5784", "Hebrew", "+", 5784, 7, 0, false},
		{"HEBREW ADS 5783", "Hebrew", "+", 5783, 6, 0, false},
		{"@#DFRENCH R@ 6 COMP 3", "French Republican", "+", 3, 13, 6, false},
		{"FRENCH_R VEND 2", "French Republican", "+", 2, 1, 0, false},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			date, err := Parse(tc.raw)
			if err != nil || date.Calendar != tc.calendar || date.First == nil {
				t.Fatal(date, err)
			}
			part := date.First
			value := func(n *int) int {
				if n == nil {
					return 0
				}
				return *n
			}
			if part.Sign != tc.sign || value(part.Year) != tc.year || value(part.Month) != tc.month || value(part.Day) != tc.day || part.DualYear != tc.dual {
				t.Fatal(part)
			}
		})
	}
	for _, raw := range []string{"1739/1", "1739/41", "1739/01740", "1739/4X", "1739/", "9999/0"} {
		if _, err := Parse(raw); err == nil {
			t.Fatal("invalid dual year accepted", raw)
		}
	}
	date, err := Parse("INT 1850 (about eighteen fifty)")
	if err != nil || date.Modifier != "INT" || date.Text != "about eighteen fifty" || date.First == nil {
		t.Fatal(date, err)
	}
}

func TestParseFrenchRepublicanMonthFixture(t *testing.T) {
	fixture, err := os.ReadFile("testdata/french-republican-date.txt")
	if err != nil {
		t.Fatal(err)
	}
	date, err := Parse(strings.TrimSpace(string(fixture)))
	if err != nil || date.Calendar != "French Republican" || date.First == nil {
		t.Fatal(date, err)
	}
	first := date.First
	if first.Year == nil || *first.Year != 2 || first.Month == nil || *first.Month != 11 || first.Day == nil || *first.Day != 1 {
		t.Fatal("French Republican month mapping changed", first)
	}
}
