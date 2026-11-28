package importplan

import (
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
)

func TestConvertGEDCOMDateKeepsGregorianPrecisionAndModifiers(t *testing.T) {
	for _, tc := range []struct{ raw, display string }{
		{"1900", "1900"},
		{"BET DEC 1900 AND 1900", "between 1900-12 and 1900"},
		{"FROM 29 FEB 2000 TO FEB 2000", "from 2000-02-29 to 2000-02"},
		{"FEB 1900", "1900-02"},
		{"28 FEB 1900", "1900-02-28"},
		{"ABT 1900", "about 1900"},
		{"CAL 1900", "calculated 1900"},
		{"EST 1900", "estimated 1900"},
		{"BEF FEB 1900", "before 1900-02"},
		{"AFT 1900", "after 1900"},
		{"FROM 1900", "from 1900"},
		{"TO 1902", "to 1902"},
		{"BET 28 FEB 1900 AND MAR 1902", "between 1900-02-28 and 1902-03"},
		{"FROM 1900 TO 2 MAR 1902", "from 1900 to 1902-03-02"},
		{"GREGORIAN 29 FEB 2000", "2000-02-29"},
		{"@#DGREGORIAN@ FEB 1900", "1900-02"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			date := collection.DecodeGEDCOMDate(tc.raw)
			converted, issue, err := convertDate(&date)
			if err != nil || issue != "" || dates.DateText(converted) != tc.display {
				t.Fatal(converted, issue, err)
			}
		})
	}
}

func TestConvertGEDCOMDatePreservesLegacyPhrase(t *testing.T) {
	date := collection.DecodeGEDCOMDate("(early childhood)")
	converted, issue, err := convertDate(&date)
	if err != nil || issue != "" || converted.Str("modifier") != "6" || converted.Str("text") != date.Raw {
		t.Fatal(converted, issue, err)
	}
}

func TestConvertGEDCOMDatePreservesUnsupportedAndInvalidExpressions(t *testing.T) {
	for _, raw := range []string{
		"0 JAN 1900", "31 FEB 1900", "0", "-1900", "+1900", "10000",
		"BET 1900 AND 31 FEB 1902", "BET 1900 AND 0 JAN 1902", "BET 1902 AND 1900",
		"BET 1900 AND @#DJULIAN@ 1902", "BET GREGORIAN 1900 AND 1902/03", "BET JULIAN 1699/00 AND 1702", "GREGORIAN 1699/00",
		"INT 1850", "HEBREW 31 TSH 5784", "FRENCH_R 7 COMP 3",
		"BET @#DJULIAN@ 1700 AND 1701", "FROM JULIAN 1700 TO 1701",
		"@#DJULIAN@ BET 1700 AND 1701", "@#DJULIAN@ ABT 1700",
	} {
		t.Run(raw, func(t *testing.T) {
			date := collection.DecodeGEDCOMDate(raw)
			converted, issue, err := convertDate(&date)
			if err != nil || issue == "" || converted.Str("modifier") != "6" || converted.Str("text") != raw {
				t.Fatal(converted, issue, err)
			}
		})
	}
}

func TestConvertGEDCOMDateCalendarsErasAndDualYears(t *testing.T) {
	for _, tc := range []struct{ raw, display string }{
		{"44 BCE", "-044"},
		{"JULIAN 15 MAR 44 B.C.", "-044-03-15 (Julian)"},
		{"21 FEB 1699/00", "1699/1700-02-21 (Julian)"},
		{"BET 1900 AND 1902/03", "between 1900 and 1902/1903 (Julian)"},
		{"FROM 12 FEB 1699/00 TO 1702", "from 1699/1700-02-12 to 1702 (Julian)"},
		{"@#DJULIAN@ FEB 1700", "1700-02 (Julian)"},
		{"BEF @#DJULIAN@ FEB 1700", "before 1700-02 (Julian)"},
		{"ABT @#DHEBREW@ TSH 5784", "about 5784-01 (Hebrew)"},
		{"FROM @#DJULIAN@ 1700 TO @#DJULIAN@ FEB 1701", "from 1700 to 1701-02 (Julian)"},
		{"@#DHEBREW@ 1 TSH 5784", "5784-01-01 (Hebrew)"},
		{"HEBREW ADS 5783", "5783-06 (Hebrew)"},
		{"@#DFRENCH R@ 6 COMP 3", "0003-13-06 (French Republican)"},
		{"BET JULIAN FEB 1700 AND JULIAN MAR 1700", "between 1700-02 and 1700-03 (Julian)"},
		{"FROM 44 BC TO 43 BCE", "from -044 to -043"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			date, issue, err := convertDate(&collection.Date{Kind: collection.DateKindGEDCOM, Raw: tc.raw})
			if err != nil || issue != "" || dates.DateText(date) != tc.display {
				t.Fatal(date, issue, err, dates.DateText(date))
			}
		})
	}
	raw := "INT 1850 (about eighteen fifty)"
	date, issue, err := convertDate(&collection.Date{Kind: collection.DateKindGEDCOM, Raw: raw})
	if err != nil || issue == "" || dates.DateText(date) != "calculated 1850" || date.Str("text") != raw || date.Str("quality") != "2" || date.Str("modifier") != "0" {
		t.Fatal(date, issue, err)
	}
}
