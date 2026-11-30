package collection

import "testing"

func TestDecodeGEDCOMDateGregorianComponents(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		year     int
		month    int
		day      int
		modifier string
		endYear  int
	}{
		{"1 JAN 1900", 1900, 1, 1, "", 0},
		{"FEB 1900", 1900, 2, 0, "", 0},
		{"ABT 1900", 1900, 0, 0, "ABT", 0},
		{"BET 1900 AND 1902", 1900, 0, 0, "BET", 1902},
		{"FROM 1900 TO 1902", 1900, 0, 0, "FROM TO", 1902},
		{"GREGORIAN 29 FEB 2000", 2000, 2, 29, "", 0},
		{"@#DGREGORIAN@ FEB 1900", 1900, 2, 0, "", 0},
		{"BET GREGORIAN 1900 AND @#DGREGORIAN@ 1902", 1900, 0, 0, "BET", 1902},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			date := DecodeGEDCOMDate(tc.raw)
			if date.Raw != tc.raw || date.Kind != "gedcom" || date.Modifier != tc.modifier || date.First == nil || *date.First.Year != tc.year {
				t.Fatal(date)
			}
			component := func(value *int) int {
				if value == nil {
					return 0
				}
				return *value
			}
			if component(date.First.Month) != tc.month || component(date.First.Day) != tc.day {
				t.Fatal(date.First)
			}
			if tc.endYear == 0 && date.Second != nil || tc.endYear != 0 && (date.Second == nil || *date.Second.Year != tc.endYear) {
				t.Fatal(date.Second)
			}
		})
	}
}

func TestDecodeGEDCOMDateDoesNotExposeUnsafeComponents(t *testing.T) {
	for _, raw := range []string{
		"0 JAN 1900", "31 FEB 1900", "29 FEB 1900", "31 APR 1900", "0000", "-1900", "+1900", "10000",
		"BET 1900 AND 31 FEB 1902", "BET 1900 AND 0 JAN 1902", "BET 1902 AND 1900",
		"BET 1900", "BET 1900 AND", "FROM 1900 TO", "1 1 1900", "GREGORIAN 0",
		"JULIAN 31 APR 1750", "HEBREW 31 TSH 5784", "HEBREW 1 ADS 5784 BCE", "FRENCH_R 7 COMP 3",
		"INT 1850", "INT 1850 ()", "1699/1701", "GREGORIAN 1699/00",
	} {
		t.Run(raw, func(t *testing.T) {
			date := DecodeGEDCOMDate(raw)
			if date.Raw != raw || date.Kind != "gedcom" || date.First != nil || date.Second != nil {
				t.Fatal(date)
			}
		})
	}
}

func TestDecodeGEDCOMDatePreservesLegacyPhrase(t *testing.T) {
	raw := "(early childhood)"
	date := DecodeGEDCOMDate(raw)
	if date.Raw != raw || date.Kind != "gedcom" || date.Text != "early childhood" || date.First != nil {
		t.Fatal(date)
	}
}
