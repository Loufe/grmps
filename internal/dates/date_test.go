package dates

import (
	"encoding/json"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestSameStructuredDateKeepsDateSemantics(t *testing.T) {
	parse := func(text string) map[string]any {
		t.Helper()
		date, err := ParseDate(text)
		if err != nil {
			t.Fatal(err)
		}
		return date
	}
	base := parse("1735-05-10 (Julian, Mar25)")
	for _, text := range []string{
		"1735-05-10", "1735-05-10 (Julian)", "1735-05 (Julian, Mar25)",
		"about 1735-05-10 (Julian, Mar25)", "estimated 1735-05-10 (Julian, Mar25)",
		"text: 1735-05-10 (Julian, Mar25)",
	} {
		if SameStructuredDate(base, parse(text)) {
			t.Errorf("%q matched the structured date %s", text, DateText(base))
		}
	}
	same := parse("1735-05-10 (Julian, Mar25)")
	same["sortval"] = json.Number("1")
	if !SameStructuredDate(base, same) || SameStructuredDate(parse(""), parse("")) {
		t.Fatal("structured dates should match independently of sort keys, and only when components are present")
	}
}

func TestCalendarDatesMatchNativeGrampsSortValues(t *testing.T) {
	// Expected SDNs were checked with Gramps 6.0.8 Date.set, including its
	// historical Swedish exceptions and later-year dual-date tuple.
	for _, test := range []struct {
		input    string
		sort     int
		timeline int
	}{
		{"2000-01-01", 2451545, 2451545},
		{"1900-02-29 (Julian)", 2415092, 2415092},
		{"5784-07-01 (Hebrew)", 2460381, 2460381},
		{"5783-13-29 (Hebrew)", 2460203, 2460203},
		{"0012-03-15 (French Republican)", 2379932, 2379932},
		{"0011-13-06 (French Republican)", 2379857, 2379857},
		{"1300-01-15 (Persian)", 2422784, 2422784},
		{"1250-01-15 (Islamic)", 2391058, 2391058},
		{"1712-02-30 (Swedish)", 2346425, 2346425},
		{"1735-03-10 (Julian, Mar25)", 2354835, 2354835},
		{"1735-04-10 (Julian, Mar25)", 2354866, 2354501},
		{"1731/1732-02-11 (Julian)", 2353712, 2353712},
	} {
		t.Run(test.input, func(t *testing.T) {
			date, err := ParseDate(test.input)
			if err != nil || scalarText(date["sortval"]) != strconv.Itoa(test.sort) || DateText(date) != test.input {
				t.Fatal("native calendar, tuple or serial day lost", date, err, DateText(date))
			}
			withoutSort := maps.Clone(date)
			delete(withoutSort, "sortval")
			if value, ok := Sort(withoutSort); !ok || value != int64(test.timeline) {
				t.Fatal("timeline fallback disagrees with native sort key", value, ok)
			}
			if value, ok := Sort(date); !ok || value != int64(test.timeline) {
				t.Fatal("timeline did not apply the recorded new-year convention", value, ok)
			}
		})
	}
	dual, err := ParseDate("1731/32-02-11")
	if err != nil || scalarText(dual["calendar"]) != "1" || DateText(dual) != "1731/1732-02-11 (Julian)" || dual["dateval"].([]any)[2] != json.Number("1732") || dual["dateval"].([]any)[3] != true {
		t.Fatal("abbreviated dual year did not retain the later native year", dual, err)
	}
	for _, input := range []string{"1856-02-30 (Julian)", "1700-02-29 (Swedish)", "1753-02-18 (Swedish)", "0012-13-06 (French Republican)", "1299-12-30 (Persian)", "1250-12-30 (Islamic)", "5783-07-01 (Hebrew)", "5783-14-01 (Hebrew)", "1731/33", "1731/32 (Gregorian)", "1731/32 (Hebrew)", "1880 (Unknown)", "1880 (Hebrew, Mar25)", "between 1735-04-01 and 1736-01-01 (Julian, Mar25)"} {
		if _, err := ParseDate(input); err == nil {
			t.Errorf("invalid native calendar date accepted: %s", input)
		}
	}
	for _, input := range []string{"from to 1900", "between ȺȺȺȺȺȺȺȺ and 1", "from ȺȺȺȺȺȺȺȺ to 1", "estimated ȺȺȺȺ"} {
		if _, err := ParseDate(input); err == nil {
			t.Errorf("malformed date accepted: %s", input)
		}
	}
	if date, err := ParseDate("FROM 1880 To 1882"); err != nil || DateText(date) != "from 1880 to 1882" {
		t.Fatal("mixed-case range keywords were not recognised", date, err)
	}
}

func TestDateTextReadsBackDayWithoutMonthAndCustomNewYear(t *testing.T) {
	// Native objects as Gramps stores them: a day whose month is unknown keeps
	// month 0, and a custom new year is a [month, day] pair.
	for _, test := range []struct {
		native, text string
		sort         int
	}{
		{`{"calendar":0,"modifier":0,"quality":0,"newyear":0,"dateval":[11,0,1700,false]}`, "1700-00-11", 2341983},
		{`{"calendar":0,"modifier":0,"quality":0,"newyear":0,"dateval":[11,0,0,false]}`, "--00-11", 1721436},
		{`{"calendar":1,"modifier":0,"quality":0,"newyear":0,"dateval":[11,0,1732,true]}`, "1731/1732-00-11 (Julian)", 0},
		{`{"calendar":0,"modifier":4,"quality":0,"newyear":0,"dateval":[5,0,1700,false,9,0,1701,false]}`, "between 1700-00-05 and 1701-00-09", 0},
		{`{"calendar":0,"modifier":5,"quality":0,"newyear":0,"dateval":[5,0,0,false,9,0,0,false]}`, "from --00-05 to --00-09", 0},
		{`{"calendar":5,"modifier":0,"quality":0,"newyear":0,"dateval":[30,0,1250,false]}`, "1250-00-30 (Islamic)", 0},
		{`{"calendar":1,"modifier":0,"quality":0,"newyear":[5,1],"dateval":[10,4,1735,false]}`, "1735-04-10 (Julian, 5-1)", 0},
		{`{"calendar":0,"modifier":0,"quality":0,"newyear":[5,1],"dateval":[1,6,1700,false]}`, "1700-06-01 (5-1)", 0},
		{`{"calendar":1,"modifier":0,"quality":0,"newyear":[3,25],"dateval":[10,4,1735,false]}`, "1735-04-10 (Julian, 3-25)", 0},
		{`{"calendar":6,"modifier":0,"quality":0,"newyear":[2,29],"dateval":[0,2,1705,false]}`, "1705-02 (Swedish, 2-29)", 0},
		{`{"calendar":1,"modifier":3,"quality":1,"newyear":[3,25],"dateval":[10,0,1735,false]}`, "estimated about 1735-00-10 (Julian, 3-25)", 0},
		{`{"calendar":1,"modifier":5,"quality":0,"newyear":[9,1],"dateval":[0,0,1735,false,0,0,1736,false]}`, "from 1735 to 1736 (Julian, 9-1)", 0},
	} {
		t.Run(test.text, func(t *testing.T) {
			var native map[string]any
			decoder := json.NewDecoder(strings.NewReader(test.native))
			decoder.UseNumber()
			if err := decoder.Decode(&native); err != nil {
				t.Fatal(err)
			}
			if got := DateText(native); got != test.text {
				t.Fatalf("DateText(%s) = %q, want %q", test.native, got, test.text)
			}
			parsed, err := ParseDate(test.text)
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"calendar", "modifier", "quality", "newyear", "dateval"} {
				if !reflect.DeepEqual(parsed[field], native[field]) {
					t.Fatalf("%s changed: %v, want %v", field, parsed[field], native[field])
				}
			}
			if test.sort != 0 && scalarText(parsed["sortval"]) != strconv.Itoa(test.sort) {
				t.Fatalf("sort value %s differs from native Gramps %d", scalarText(parsed["sortval"]), test.sort)
			}
		})
	}
	padded, err := ParseDate("1735-04-10 (Julian, 03-25)")
	if err != nil || !reflect.DeepEqual(padded["newyear"], []any{json.Number("3"), json.Number("25")}) || DateText(padded) != "1735-04-10 (Julian, 3-25)" {
		t.Fatal("zero-padded custom new year was not read as a custom new-year day", padded, err)
	}
	coded, err := ParseDate("1735-04-10 (Julian, Mar25)")
	if err != nil || coded["newyear"] != json.Number("2") {
		t.Fatal("coded new year became a custom new-year day", coded, err)
	}
	for _, input := range []string{"1700-00", "--00", "1700-00-00", "1700-00-32", "1250-00-31 (Islamic)", "1735-04-10 (Julian, 13-1)", "1735-04-10 (Julian, 0-1)", "1735-04-10 (Julian, 4-31)", "1735-04-10 (Julian, 2-30)", "1735-04-10 (Julian, 5-1-2)", "1735-04-10 (5-1, Julian)", "5784-07-01 (Hebrew, 5-1)", "between 1735-06-01 and 1736 (Julian, 5-1)"} {
		if _, err := ParseDate(input); err == nil {
			t.Errorf("invalid day-without-month or new-year date accepted: %s", input)
		}
	}
	// Dates on or after the custom new-year day belong to the previous
	// historical year, as in Gramps Date._adjust_newyear.
	for input, want := range map[string]int{"1735-04-30 (Julian, 5-1)": calendarSDN(1, 1735, 4, 30), "1735-05-01 (Julian, 5-1)": calendarSDN(1, 1734, 5, 1)} {
		date, _ := ParseDate(input)
		withoutSort := maps.Clone(date)
		delete(withoutSort, "sortval")
		for _, event := range []map[string]any{{"date": date}, {"date": withoutSort}} {
			if value, ok := Sort(event["date"].(map[string]any)); !ok || value != int64(want) {
				t.Fatal("timeline ignored the custom new-year day", input, value, ok)
			}
		}
		if low, high, ok := Interval(date); !ok || low != high || low != int64(want) {
			t.Fatal("date filter ignored the custom new-year day", input, low, high, ok)
		}
	}
}

func TestDateTextMalformedValuesFallback(t *testing.T) {
	for _, test := range []struct {
		name, native, want string
	}{
		{"missing tuple", `{"text":"written date"}`, "written date"},
		{"short tuple", `{"dateval":[1,2,2000],"text":"written date"}`, "written date"},
		{"string number", `{"dateval":["1",2,2000,false],"text":"written date"}`, "written date"},
		{"decimal number", `{"dateval":[1.0,2,2000,false],"text":"written date"}`, "written date"},
		{"overflow number", `{"dateval":[1,2,9223372036854775808,false],"text":"written date"}`, "written date"},
		{"empty tuple", `{"dateval":[0,0,0,false],"text":"written date"}`, "written date"},
		{"short range", `{"modifier":4,"quality":1,"calendar":1,"dateval":[1,2,2000,false,2,2,2001],"text":"written date"}`, "written date"},
		{"empty range end", `{"modifier":5,"dateval":[1,2,2000,false,0,0,0,false],"text":"written date"}`, "written date"},
		{"invalid range end", `{"modifier":4,"dateval":[1,2,2000,false,1,2,"2001",false],"text":"written date"}`, "written date"},
		{"text modifier", `{"modifier":6,"quality":1,"calendar":1,"dateval":[1,2,2000,false],"text":"written date"}`, "written date"},
		{"numeric text", `{"text":123}`, "123"},
		{"non-scalar text", `{"text":false}`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var date map[string]any
			decoder := json.NewDecoder(strings.NewReader(test.native))
			decoder.UseNumber()
			if err := decoder.Decode(&date); err != nil {
				t.Fatal(err)
			}
			if got := DateText(date); got != test.want {
				t.Fatalf("DateText(%s) = %q, want %q", test.native, got, test.want)
			}
		})
	}
	for _, value := range []any{1, int64(1), float64(1), "1"} {
		date := map[string]any{"dateval": []any{value, json.Number("2"), json.Number("2000"), false}, "text": "written date"}
		if got := DateText(date); got != "written date" {
			t.Errorf("DateText accepted %T tuple value: %q", value, got)
		}
	}
}

func TestDateTextConventionFallback(t *testing.T) {
	for _, test := range []struct {
		name              string
		calendar, newYear any
		want              string
	}{
		{"unknown codes", json.Number("99"), json.Number("99"), "2000 (calendar 99, new year 99)"},
		{"negative codes", json.Number("-1"), json.Number("-1"), "2000 (calendar -1, new year -1)"},
		{"unknown names", "unknown", "unknown", "2000 (calendar unknown, new year unknown)"},
		{"padded codes", "00", "00", "2000 (Gregorian, Jan1)"},
		{"non-native scalars", 1, 2, "2000"},
		{"short custom new year", "0", []any{json.Number("5")}, "2000"},
		{"long custom new year", "0", []any{json.Number("5"), json.Number("1"), json.Number("2")}, "2000"},
		{"unvalidated custom new year", "0", []any{"month", "day"}, "2000 (month-day)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			date := map[string]any{
				"dateval":  []any{json.Number("0"), json.Number("0"), json.Number("2000"), false},
				"calendar": test.calendar,
				"newyear":  test.newYear,
			}
			if got := DateText(date); got != test.want {
				t.Fatalf("DateText(%v) = %q, want %q", date, got, test.want)
			}
		})
	}
}
