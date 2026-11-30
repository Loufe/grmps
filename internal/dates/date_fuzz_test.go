package dates

import (
	"reflect"
	"testing"
)

// FuzzParseDateTextRoundTrip checks that DateText writes every parsed date in a
// form ParseDate reads back to the same native value, and that ParseDate never
// panics. Text-only dates read back through their text: prefix.
func FuzzParseDateTextRoundTrip(f *testing.F) {
	for _, seed := range []string{
		"", "1880", "1880-03", "1880-03-04", "-1880", "--03-04", "--00-11", "1700-00-11", "1731/32-02-11", "1731/1732-00-11 (Julian)",
		"before 1900", "after 1900-01", "about 1850", "circa 1850", "estimated 1820", "calculated about 1820-05",
		"between 1700-00-05 and 1701-00-09", "from 1880 to 1882", "FROM 1880 To 1882", "from 1735 to 1736 (Julian, 9-1)", "from 1900", "to 1900",
		"5784-07-01 (Hebrew)", "0012-03-15 (French Republican)", "1300-01-15 (Persian)", "1250-00-30 (Islamic)", "1712-02-30 (Swedish)",
		"1735-04-10 (Julian, Mar25)", "1735-04-10 (Julian, 3-25)", "1705-02 (Swedish, 2-29)", "estimated about 1735-00-10 (Julian, 3-25)",
		"text:sometime in spring", "text: ", "1880 (Unknown)", "between 1900 and 1800", "from to 1900", "estimated ȺȺȺȺ",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		parsed, err := ParseDate(input)
		if err != nil {
			return
		}
		if err := ValidateDate(parsed); err != nil {
			t.Fatalf("ParseDate(%q) returned an invalid native date %v: %v", input, parsed, err)
		}
		text := DateText(parsed)
		if scalarText(parsed["modifier"]) == "6" {
			text = "text:" + text
		}
		again, err := ParseDate(text)
		if err != nil {
			t.Fatalf("DateText(ParseDate(%q)) = %q does not parse: %v", input, text, err)
		}
		for _, field := range []string{"calendar", "modifier", "quality", "newyear", "dateval", "sortval", "text"} {
			if !reflect.DeepEqual(again[field], parsed[field]) {
				t.Fatalf("%q -> %q changed %s: %v, want %v", input, text, field, again[field], parsed[field])
			}
		}
	})
}
