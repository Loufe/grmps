package resource

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestReadableDateRoundTripsAndNativeSortValues(t *testing.T) {
	for _, input := range []string{"1880", "1880-02", "2000-02-29", "--11", "--11-06", "--02-29", "about --11-06", "estimated --11", "before 1880", "after 1880-02", "about 1880", "estimated about 1880", "calculated 1900-01-01", "between 1880 and 1882", "from 1880-02 to 1882-03", "between --04 and --06", "from 1880", "to 1900", "text:parish feast day"} {
		t.Run(input, func(t *testing.T) {
			date, err := dates.ParseDate(input)
			if err != nil {
				t.Fatal(err)
			}
			want := input
			if input == "text:parish feast day" {
				want = "parish feast day"
			}
			if got := dates.DateText(date); got != want {
				t.Fatalf("date precision/modifier lost: %s = %s (%v)", input, got, date)
			}
			if err := validatePatch(Events, Object{"date": date}); err != nil {
				t.Fatal(err)
			}
		})
	}
	date, _ := dates.ParseDate("2000-01-01")
	if Object(date).Str("sortval") != "2451545" || !reflect.DeepEqual(date["dateval"], []any{json.Number("1"), json.Number("1"), json.Number("2000"), false}) {
		t.Fatalf("wrong native tuple or serial day: %v", date)
	}
	yearless, _ := dates.ParseDate("--11-06")
	if Object(yearless).Str("sortval") != "1721735" || !reflect.DeepEqual(yearless["dateval"], []any{json.Number("6"), json.Number("11"), json.Number("0"), false}) {
		t.Fatalf("unknown year was inferred or sorted differently from native Gramps: %v", yearless)
	}
	empty, _ := dates.ParseDate("")
	if Object(empty).Str("sortval") != "0" || dates.DateText(empty) != "" {
		t.Fatalf("date clear retained date/sort value: %v", empty)
	}
	for _, invalid := range []string{"0000", "0000-11-06", "--00", "--13", "--11-00", "--02-30", "--04-31", "1900-02-29", "1880-13", "1880-00", "1880-12-00", "1880-04-31", "02/03/1880", "between 1882 and 1880", "between --11 and --06", "between --06 and 1880", "between 1880 and --06", "between 1880", "from 1880 to ", "text:"} {
		if _, err := dates.ParseDate(invalid); err == nil {
			t.Errorf("invalid/ambiguous date accepted: %s", invalid)
		}
	}
}

func TestReadablePatchDatesResetKnownFieldsAndPreserveMetadata(t *testing.T) {
	var before, input Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"date":{"calendar":1,"modifier":4,"quality":1,"dateval":[1,1,1900,false,1,1,1902,false],"sortval":1,"text":"old","newyear":1,"future":9007199254740993}}`), &before))
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"date":"about 1880"}`), &input))
	patch, err := MutationPatch(Events, input, nil, []string{"date=2000-01-01"})
	if err != nil {
		t.Fatal(err)
	}
	after, err := ApplyPatch(Events, before, patch)
	date := after.Obj("date")
	if err != nil || date.Str("calendar") != "0" || date.Str("modifier") != "0" || date.Str("quality") != "0" || date.Str("newyear") != "0" || date.Str("sortval") != "2451545" || date.Str("text") != "" || date.Str("future") != "9007199254740993" {
		t.Fatalf("date patch retained stale native fields or lost metadata: %v, %v", after, err)
	}
	if input.Str("date") != "about 1880" || before.Obj("date").Str("sortval") != "1" {
		t.Fatal("normalization aliased inputs")
	}
	patch, _ = MutationPatch(Events, nil, nil, []string{"date="})
	after, err = ApplyPatch(Events, before, patch)
	if err != nil || dates.DateText(after.Obj("date")) != "" || after.Obj("date").Str("sortval") != "0" || after.Obj("date").Str("future") != "9007199254740993" {
		t.Fatalf("date clear lost metadata: %v, %v", after, err)
	}
}

func TestNativeDatesRejectMalformedTuplesAndMergedRanges(t *testing.T) {
	for _, input := range []string{`{"date":{"dateval":[1,1]}}`, `{"date":{"modifier":4,"dateval":[0,0,1880,false]}}`, `{"date":{"dateval":["wrong",0,1880,false]}}`, `{"date":{"dateval":[0,0,1880,0]}}`} {
		var patch Object
		testcheck.Require(t).Error(jsoninput.Decode([]byte(input), &patch))
		if err := validatePatch(Events, patch); err == nil {
			t.Fatalf("malformed date reached the write boundary: %s", input)
		}
	}
	var before Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"date":{"dateval":[0,0,1880,false],"modifier":0}}`), &before))
	patch, err := MutationPatch(Events, nil, nil, []string{"date.modifier=4"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyPatch(Events, before, patch); err == nil {
		t.Fatal("merged range retained a four-value single date tuple")
	}
}

func TestRangesAcceptContainingPeriodsWithoutChangingNativePrecision(t *testing.T) {
	for _, input := range []string{
		"between 1900-12 and 1900", "from 1900-12-31 to 1900", "between 2000-02-29 and 2000-02",
		"between --02-29 and --02", "between --11-30 and --11",
		"between 1900-02-29 and 1900-02 (Julian)", "between 5784-13-29 and 5784 (Hebrew)",
		"between 0011-13-06 and 0011 (French Republican)", "between 1300-12-29 and 1300 (Persian)",
		"between 1250-12-29 and 1250 (Islamic)", "between 1712-02-30 and 1712-02 (Swedish)",
		"between 1753-02-17 and 1753-02 (Swedish)",
		"between 1735-03-24 and 1735 (Julian, Mar25)", "between 1735-03-20 and 1735-03 (Julian, Mar25)",
	} {
		t.Run(input, func(t *testing.T) {
			date, err := dates.ParseDate(input)
			if err != nil || dates.DateText(date) != input {
				t.Fatal("containing period rejected or precision changed", date, err)
			}
			values := date["dateval"].([]any)
			if len(values) != 8 {
				t.Fatal("range lost native endpoints", date)
			}
			// The final written endpoint remains partial, rather than acquiring an
			// invented exact day for the range comparison.
			if values[4] != json.Number("0") {
				t.Fatal("end period became an exact day", date)
			}
			if err := validatePatch(Events, Object{"date": date}); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, input := range []string{
		"between 1700-02-01 and 1700-12-01 (Julian, Mar25)",
		"between 1901 and 1900", "between 2000-03-01 and 2000-02", "between --03-01 and --02",
		"between 5784-13-29 and 5784-12 (Hebrew)", "between 0012-01-01 and 0011 (French Republican)",
		"between 1301-01-01 and 1300 (Persian)", "between 1251-01-01 and 1250 (Islamic)",
		"between 1712-03-01 and 1712-02 (Swedish)",
	} {
		if _, err := dates.ParseDate(input); err == nil {
			t.Error("genuinely reversed range accepted", input)
		}
	}
}
