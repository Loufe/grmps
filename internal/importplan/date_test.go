package importplan

import (
	"errors"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/fault"
)

func TestConvertNativeDate(t *testing.T) {
	for _, tc := range []struct {
		raw, modifier, quality string
		review                 bool
	}{
		{"D.+18800000..+00000000..", "0", "0", false}, {"DB+18800501..+00000000..", "1", "0", false}, {"D.+18800501.A+00000000..", "3", "0", false}, {"D.+18800501.E+00000000..", "0", "1", false}, {"DR+18800000..+18820000..", "4", "0", false}, {"DS+18800000..+18820000..", "5", "0", false}, {"D.+17000101/.+00000000..", "6", "0", true}, {"D.-01000101..+00000000..", "6", "0", true}, {"TChristmas 1880", "6", "0", false}, {"bad date", "6", "0", true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			date := collection.DecodeDate(tc.raw)
			v, issue, err := convertDate(&date)
			if err != nil || v.Str("modifier") != tc.modifier || v.Str("quality") != tc.quality || (issue != "") != tc.review {
				t.Fatal(v, issue, err)
			}
		})
	}
}

func TestNativeDashRangesAndUnknownYearsRetainPrecision(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
	}{
		{"D-+19100000..+19160000..", "between 1910 and 1916"},
		{"D-+19100500..+19160615..", "between 1910-05 and 1916-06-15"},
		{"D-+19100000.E+19160000..", "estimated between 1910 and 1916"},
		{"D.+00001106..+00000000..", "--11-06"},
		{"D.+00001100..+00000000..", "--11"},
		{"D.+00000229..+00000000..", "--02-29"},
		{"D.+00001106.A+00000000..", "about --11-06"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			decoded := collection.DecodeDate(tc.raw)
			date, issue, err := convertDate(&decoded)
			if err != nil || issue != "" || dates.DateText(date) != tc.want {
				t.Fatalf("native date lost precision: %v %q %v", date, issue, err)
			}
		})
	}
	for _, raw := range []string{
		"D-+19160000..+19100000..", // reversed range
		"D-+19100000..+00000000..", // missing endpoint
		"D-+19100000..+19160000.A", // qualified endpoint
		"D-+00001106..+19160000..", // cannot infer the missing year
		"D.+00000431..+00000000..", // invalid day/month
		"D.+00000006..+00000000..", // day without month/year
		"D.+00000000..+00000000..", // no components
	} {
		t.Run(raw, func(t *testing.T) {
			decoded := collection.DecodeDate(raw)
			date, issue, err := convertDate(&decoded)
			if err != nil || issue == "" || date.Str("modifier") != "6" || date.Str("text") != raw {
				t.Fatalf("unsupported date was guessed or discarded: %v %q %v", date, issue, err)
			}
		})
	}
}
func TestConvertGEDCOMDates(t *testing.T) {
	for _, tc := range []struct {
		raw, modifier, quality string
		review                 bool
	}{{"1 JAN 1880", "0", "0", false}, {"ABT 1880", "3", "0", false}, {"BEF FEB 1880", "1", "0", false}, {"EST 1880", "0", "1", false}, {"CAL 1880", "0", "2", false}, {"BET 1880 AND 1882", "4", "0", false}, {"FROM 1880 TO 1882", "5", "0", false}, {"@#DJULIAN@ 1 JAN 1750", "0", "0", false}, {"(Easter 1880)", "6", "0", false}} {
		v, issue, err := convertDate(&collection.Date{Kind: "gedcom", Raw: tc.raw})
		if err != nil || v.Str("modifier") != tc.modifier || v.Str("quality") != tc.quality || (issue != "") != tc.review {
			t.Fatal(tc.raw, v, issue, err)
		}
	}
}

func TestInvalidSavedDateKeepsInputErrorClassification(t *testing.T) {
	for _, date := range []collection.Date{{Kind: "gramps", Text: "1900-02-29"}, {Kind: "text"}, {Kind: "gedcom"}} {
		_, _, err := convertDate(&date)
		var domain *fault.Error
		if !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode {
			t.Fatalf("invalid saved %s date lost its input classification: %v", date.Kind, err)
		}
	}
}
