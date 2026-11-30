package collection

import (
	"fmt"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/gedcomdate"
)

// Native converts a collection date to the native Gramps date written on
// import, with a reason when the conversion keeps reviewed text. Every
// adapter's dates normalize here, so filters, matching and imports agree.
//
// RootsMagic stores structure and confidence separately. Slash years, BCE,
// unsupported qualifiers and unsupported calendars stay explicit text; callers
// must review the diagnostic before accepting that conversion.
// https://github.com/RichardOtter/Genealogy-scripts/blob/main/RMpy%20package/RMpy/RMDate.py
func (d *Date) Native() (map[string]any, string, error) {
	if d == nil || d.Kind == DateKindEmpty {
		v, e := dates.ParseDate("")
		return v, "", e
	}
	switch d.Kind {
	case DateKindGEDCOM:
		return nativeGEDCOMDate(d.Raw)
	case DateKindGramps:
		v, e := dates.ParseDate(d.Text)
		return v, "", e
	case DateKindText:
		v, e := dates.ParseDate("text:" + d.Text)
		return v, "", e
	}
	text, reason := componentDateExpression(d)
	if reason == "" {
		v, err := dates.ParseDate(text)
		if err == nil {
			return v, "", nil
		}
		reason = "invalid native date preserved as text"
	}
	v, e := dates.ParseDate("text:" + d.Raw)
	return v, reason, e
}

// componentDateExpression writes a RootsMagic component date in the shared
// native date parser's syntax, or returns why it must stay text.
func componentDateExpression(d *Date) (string, string) {
	if d.Kind != DateKindComponents || d.Format != "D" || d.First == nil {
		return "", "unsupported native date encoding preserved as text"
	}
	first, err := componentDatePart(d.First)
	if err != nil {
		return "", err.Error() + " preserved as text"
	}
	prefix, ok := map[string]string{".": "", "A": "after ", "B": "before ", "F": "from ", "T": "to ", "R": "between ", "S": "from ", "-": "between "}[d.Modifier]
	if !ok {
		return "", "unsupported date structure preserved as text"
	}
	prefix, reason := componentDateQuality(d.First.Flags[1:], prefix)
	if reason != "" {
		return "", reason
	}
	text := prefix + first
	if d.Modifier != "R" && d.Modifier != "S" && d.Modifier != "-" {
		if d.Second != nil && (d.Second.Year != nil || d.Second.Month != nil || d.Second.Day != nil) {
			return "", "unexpected second date preserved as text"
		}
		return text, ""
	}
	second, err := componentDatePart(d.Second)
	if err != nil {
		return "", "unsupported range endpoint preserved as text"
	}
	if d.Second.Flags[1:] != "." {
		return "", "range endpoint confidence preserved as text"
	}
	join := " and "
	if d.Modifier == "S" {
		join = " to "
	}
	return text + join + second, ""
}

func componentDatePart(p *DatePart) (string, error) {
	if p == nil || p.Sign != "+" || len(p.Flags) != 2 || p.Flags[0] != '.' {
		return "", fmt.Errorf("BCE or slash-year date")
	}
	var parts [3]int
	for i, value := range []*int{p.Year, p.Month, p.Day} {
		if value != nil {
			parts[i] = *value
		}
	}
	year, month, day := parts[0], parts[1], parts[2]
	if year == 0 && month == 0 {
		return "", fmt.Errorf("missing year and month")
	}
	if day != 0 && month == 0 {
		return "", fmt.Errorf("day without month")
	}
	return dates.EndpointText(year, month, day, false), nil
}

// componentDateQuality adds a confidence flag's native quality to a modifier
// prefix, or returns why the combination must stay text.
func componentDateQuality(quality, prefix string) (string, string) {
	switch quality {
	case ".":
		return prefix, ""
	case "A", "C":
		if prefix != "" {
			return "", "compound date confidence preserved as text"
		}
		return "about ", ""
	case "E":
		return "estimated " + prefix, ""
	case "L":
		return "calculated " + prefix, ""
	}
	return "", "unsupported date confidence preserved as text"
}

func nativeGEDCOMDate(raw string) (map[string]any, string, error) {
	fallback := func(reason string) (map[string]any, string, error) {
		v, err := dates.ParseDate("text:" + raw)
		return v, reason, err
	}
	parsed, err := gedcomdate.Parse(raw)
	if err != nil {
		return fallback(err.Error() + " preserved as text")
	}
	if parsed.First == nil {
		return fallback("")
	}
	// Parse has already validated the expression of every date it returns
	// with an endpoint.
	v, _ := dates.ParseDate(parsed.Expression())
	if parsed.Modifier == "INT" {
		// Native Gramps has no interpreted qualifier. Its GEDCOM importer
		// uses calculated; keep the entire expression in the native comment.
		v["text"] = raw
		return v, "GEDCOM INT represented as calculated; original interpretation retained in date text", nil
	}
	return v, "", nil
}

// Year is the native year of a normalized date: the later year of a dual
// year, and 0 for text or a date without a year.
func (d *Date) Year() int {
	native, _, err := d.Native()
	if err != nil {
		return 0
	}
	return dates.Year(native)
}
