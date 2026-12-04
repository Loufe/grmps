// Package dates parses and compares native Gramps dates without record or server dependencies.
package dates

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Native date tuples and sort keys follow Gramps gen/lib/date.py.
// Copyright (C) 2000-2007 Donald N. Allingham, 2009-2013,2024 Douglas S. Blank,
// 2013 Paul Franklin, 2013-2014 Vassilii Khachaturov, 2017,2024 Nick Hall.
// GPL-2.0-or-later.
// https://github.com/gramps-project/gramps/blob/v6.0.8/gramps/gen/lib/date.py

var isoDate = regexp.MustCompile(`^(-?[0-9]{1,6})(?:/([0-9]{1,6}))?(?:-([0-9]{2})(?:-([0-9]{2}))?)?$`)
var yearlessDate = regexp.MustCompile(`^--([0-9]{2})(?:-([0-9]{2}))?$`)
var customNewYear = regexp.MustCompile(`^([0-9]{1,2})-([0-9]{1,2})$`)

// ParseDate retains the written calendar and precision in Gramps' native
// tuple, including dual years and a day without a month (YYYY-00-DD, as
// Gramps' ISO display writes it). The suffix keeps a coded or custom M-D
// new-year convention. The wire sort key follows Gramps'
// Date.recalc_sort_value; timelines apply recorded new-year conventions.
// DateText writes every such date in a form ParseDate reads back unchanged.
func ParseDate(input string) (map[string]any, error) {
	text := strings.TrimSpace(input)
	date := map[string]any{"_class": "Date", "calendar": 0, "modifier": 0, "quality": 0, "newyear": 0, "dateval": []any{0, 0, 0, false}, "sortval": 0, "text": ""}
	if text == "" {
		return nativeValue(date), nil
	}
	if hasPrefixFold(text, "text:") {
		date["modifier"], date["text"] = 6, strings.TrimSpace(text[len("text:"):])
		if date["text"] == "" {
			return nil, errors.New("text-only date is empty")
		}
		return nativeValue(date), nil
	}
	text, calendar, newYear, start, explicitCalendar, err := dateConvention(text)
	if err != nil {
		return nil, err
	}
	for prefix, quality := range map[string]int{"estimated ": 1, "calculated ": 2} {
		if hasPrefixFold(text, prefix) {
			date["quality"] = quality
			text = strings.TrimSpace(text[len(prefix):])
			break
		}
	}
	modifier := 0
	var stop string
	rangeTo := -1
	if hasPrefixFold(text, "from ") {
		rangeTo = indexFold(text[len("from "):], " to ")
	}
	switch {
	case hasPrefixFold(text, "between "):
		body := text[len("between "):]
		index := indexFold(body, " and ")
		if index < 0 {
			return nil, errors.New("date range needs between DATE and DATE")
		}
		text, stop, modifier = body[:index], body[index+len(" and "):], 4
	case rangeTo >= 0:
		body := text[len("from "):]
		text, stop, modifier = body[:rangeTo], body[rangeTo+len(" to "):], 5
	default:
		for prefix, code := range map[string]int{"before ": 1, "after ": 2, "about ": 3, "circa ": 3, "from ": 7, "to ": 8} {
			if hasPrefixFold(text, prefix) {
				text, modifier = strings.TrimSpace(text[len(prefix):]), code
				break
			}
		}
	}
	if strings.Contains(text, "/") || strings.Contains(stop, "/") {
		if explicitCalendar && calendar != 1 {
			return nil, errors.New("dual-year dates require the Julian calendar")
		}
		calendar = 1
	}
	values, sort, err := dateValues(strings.TrimSpace(text), calendar, start)
	if err != nil {
		return nil, err
	}
	if stop != "" {
		end, _, err := dateValues(strings.TrimSpace(stop), calendar, start)
		if err != nil {
			return nil, err
		}
		if (values[2] == 0) != (end[2] == 0) {
			return nil, errors.New("date range endpoints must both include or both omit the year")
		}
		startLow, _, startKnown := parsedDatePartInterval(values, calendar, start)
		_, endHigh, endKnown := parsedDatePartInterval(end, calendar, start)
		if !startKnown || !endKnown || endHigh < startLow {
			return nil, errors.New("date range ends before it starts")
		}
		if newYearAdjustment(start, values[1].(int), values[0].(int)) != 0 {
			return nil, errors.New("native Gramps cannot retain a range/span starting on or after an adjusted new-year day")
		}
		values = append(values, end...)
	} else if modifier == 4 || modifier == 5 {
		return nil, errors.New("date range needs an end date")
	}
	date["calendar"], date["newyear"] = calendar, newYear
	date["modifier"], date["dateval"], date["sortval"] = modifier, values, sort
	return nativeValue(date), nil
}

// hasPrefixFold and indexFold match ASCII keywords case-insensitively while
// returning byte offsets into the original text.
func hasPrefixFold(text, prefix string) bool {
	return len(text) >= len(prefix) && strings.EqualFold(text[:len(prefix)], prefix)
}

func indexFold(text, keyword string) int {
	for i := 0; i+len(keyword) <= len(text); i++ {
		if strings.EqualFold(text[i:i+len(keyword)], keyword) {
			return i
		}
	}
	return -1
}

// dateConvention splits a (CALENDAR[, NEWYEAR]) suffix from the date. The new
// year is a native Gramps value: a code indexing newYearNames or a custom
// [month, day] pair written M-D. start is the (month, day) the year begins on.
func dateConvention(text string) (string, int, any, [2]int, bool, error) {
	calendar, explicit := 0, false
	var newYear any = 0
	start := [2]int{}
	if index := strings.LastIndex(text, "("); index >= 0 {
		if !strings.HasSuffix(text, ")") {
			return "", 0, nil, start, false, errors.New("date calendar suffix needs a closing parenthesis")
		}
		parts := strings.Split(text[index+1:len(text)-1], ",")
		if len(parts) > 2 {
			return "", 0, nil, start, false, errors.New("date suffix must be (CALENDAR[, NEWYEAR])")
		}
		find := func(names []string, text string) int {
			return slices.IndexFunc(names, func(name string) bool { return strings.EqualFold(name, strings.TrimSpace(text)) })
		}
		ok := true
		calendar = find(calendarNames, parts[0])
		switch {
		case calendar >= 0:
			explicit = true
		case len(parts) == 1:
			calendar = 0
			newYear, start, ok = parseNewYear(parts[0])
		default:
			ok = false
		}
		if len(parts) == 2 && ok {
			newYear, start, ok = parseNewYear(parts[1])
		}
		if !ok {
			return "", 0, nil, start, false, errors.New("unknown calendar or new year; use a Gramps calendar and Jan1, Mar1, Mar25, Sep1 or a custom M-D new-year day such as 5-1")
		}
		text = strings.TrimSpace(text[:index])
	}
	if strings.ContainsAny(text, "()") {
		return "", 0, nil, start, false, errors.New("put one calendar suffix at the end of the complete date or range")
	}
	if newYear != 0 && calendar != 0 && calendar != 1 && calendar != 6 {
		return "", 0, nil, start, false, fmt.Errorf("%s has a fixed native new year", calendarNames[calendar])
	}
	return text, calendar, newYear, start, explicit, nil
}

// parseNewYear reads a coded new year or a custom M-D new-year day, as Gramps
// displays and parses them. A custom day keeps its native [month, day] form
// even when it coincides with a code.
func parseNewYear(text string) (any, [2]int, bool) {
	text = strings.TrimSpace(text)
	if code := slices.IndexFunc(newYearNames, func(name string) bool { return strings.EqualFold(name, text) }); code >= 0 {
		return code, newYearStarts[code], true
	}
	parts := customNewYear.FindStringSubmatch(text)
	if parts == nil {
		return nil, [2]int{}, false
	}
	month, _ := strconv.Atoi(parts[1])
	day, _ := strconv.Atoi(parts[2])
	if !validNewYearStart(month, day) {
		return nil, [2]int{}, false
	}
	return []any{month, day}, [2]int{month, day}, true
}

func dateValues(text string, calendar int, newYear [2]int) ([]any, int, error) {
	parts := isoDate.FindStringSubmatch(text)
	var year, month, day int
	unknownYear := false
	dual := false
	if parts != nil {
		year, _ = strconv.Atoi(parts[1])
		month, _ = strconv.Atoi(parts[3])
		day, _ = strconv.Atoi(parts[4])
		if parts[2] != "" {
			second, err := DualYear(year, parts[1], parts[2])
			if err != nil {
				return nil, 0, err
			}
			year, dual = second, true
		}
	} else if partial := yearlessDate.FindStringSubmatch(text); partial != nil {
		unknownYear = true
		month, _ = strconv.Atoi(partial[1])
		day, _ = strconv.Atoi(partial[2])
		parts = []string{text, "", "", partial[1], partial[2]}
	} else {
		return nil, 0, fmt.Errorf("invalid date %q; use YYYY[-MM[-DD]], YYYY-00-DD, YYYY/YYYY[-MM[-DD]], --MM[-DD], --00-DD, a modifier/range, or text:TEXT", text)
	}
	// Month 00 keeps a day whose month is unknown, as in Gramps' ISO display.
	if !unknownYear && year == 0 || parts[3] != "" && month < 1 && parts[4] == "" || parts[4] != "" && day < 1 {
		return nil, 0, fmt.Errorf("invalid %s date %q", calendarNames[calendar], text)
	}
	actualMonth, actualDay := max(1, month), max(1, day)
	validationYear := year
	if unknownYear {
		validationYear = 2000
	}
	validationYear += newYearAdjustment(newYear, month, day)
	if actualDay > calendarMonthDays(calendar, validationYear, actualMonth) {
		return nil, 0, fmt.Errorf("invalid %s date %q", calendarNames[calendar], text)
	}
	// Gramps computes sort values with year 1 for an unknown year, while the
	// native tuple retains 0. Never infer a year from the sorting convention.
	sortYear := year
	if sortYear == 0 {
		sortYear = 1
	}
	sort := calendarSDN(calendar, sortYear, actualMonth, actualDay)
	return []any{day, month, year, dual}, sort, nil
}

// DualYear returns the second year of a dual year written as first/suffix,
// where suffix is complete or abbreviates the following year's last digits,
// as in 1731/32 or 1739/0. Callers check that suffix is a digit string.
func DualYear(year int, first, suffix string) (int, error) {
	second, _ := strconv.Atoi(suffix)
	if len(suffix) < len(first) {
		power := 1
		for range len(suffix) {
			power *= 10
		}
		second += year / power * power
		if second <= year {
			second += power
		}
	}
	if year < 1 || second != year+1 {
		return 0, errors.New("dual years must be consecutive, for example 1731/32 or 1731/1732")
	}
	return second, nil
}

// Compare unknown-year endpoints in the same leap-year frame used by input
// validation. The native tuple and year-one sorting convention stay unchanged.
func parsedDatePartInterval(values []any, calendar int, newYear [2]int) (int64, int64, bool) {
	part := slices.Clone(values)
	for i := range 3 {
		n := values[i].(int)
		if i == 2 && n == 0 {
			n = 2000
		}
		part[i] = json.Number(strconv.Itoa(n))
	}
	return datePartInterval(part, calendar, newYear)
}

// Year returns a native date's first year, or 0 when it has none. A dual
// year is its later, new-style year, as Gramps stores it.
func Year(date map[string]any) int {
	values, _ := date["dateval"].([]any)
	if len(values) < 3 {
		return 0
	}
	year, _ := strconv.Atoi(fmt.Sprint(values[2]))
	return year
}

// TextOnly reports a date that native Gramps holds only as text.
func TextOnly(date map[string]any) bool { return scalarText(date["modifier"]) == "6" }

// SameStructuredDate compares the stored date claim, including precision and
// calendar, without comparing the derived sort value or display fields.
func SameStructuredDate(a, b map[string]any) bool {
	av, _ := a["dateval"].([]any)
	bv, _ := b["dateval"].([]any)
	if TextOnly(a) || TextOnly(b) || ValidateDate(a) != nil || ValidateDate(b) != nil || datePartText(av) == "" || datePartText(bv) == "" {
		return false
	}
	for _, field := range []string{"calendar", "modifier", "quality", "newyear"} {
		if !reflect.DeepEqual(dateComponent(a[field]), dateComponent(b[field])) {
			return false
		}
	}
	return slices.Equal(av, bv)
}

func dateComponent(value any) any {
	if value == nil {
		return json.Number("0")
	}
	return value
}

func DateText(date map[string]any) string {
	if TextOnly(date) {
		return scalarText(date["text"])
	}
	modifier := scalarText(date["modifier"])
	values, _ := date["dateval"].([]any)
	result := datePartText(values)
	if result == "" {
		return scalarText(date["text"])
	}
	switch modifier {
	case "1":
		result = "before " + result
	case "2":
		result = "after " + result
	case "3":
		result = "about " + result
	case "4", "5":
		end := datePartText(values[4:])
		if end == "" {
			return scalarText(date["text"])
		}
		if modifier == "4" {
			result = "between " + result + " and " + end
		} else {
			result = "from " + result + " to " + end
		}
	case "7":
		result = "from " + result
	case "8":
		result = "to " + result
	}
	switch scalarText(date["quality"]) {
	case "1":
		result = "estimated " + result
	case "2":
		result = "calculated " + result
	}
	return result + dateConventionText(date["calendar"], date["newyear"])
}

func datePartText(values []any) string {
	if len(values) < 4 {
		return ""
	}
	var parts [3]int
	for i := range parts {
		number, ok := values[i].(json.Number)
		if !ok {
			return ""
		}
		value, err := number.Int64()
		if err != nil {
			return ""
		}
		parts[i] = int(value)
	}
	day, month, year := parts[0], parts[1], parts[2]
	if year == 0 && month == 0 && day == 0 {
		return ""
	}
	return EndpointText(year, month, day, values[3] == true)
}

// EndpointText writes one date in ParseDate's syntax: a four-digit year, or
// "-" when it is unknown, then the known month and day, a day without a month
// after month 00. A dual year writes the year before year, then year.
func EndpointText(year, month, day int, dual bool) string {
	text := "-"
	switch {
	case year != 0 && dual:
		text = fmt.Sprintf("%04d/%04d", year-1, year)
	case year != 0:
		text = fmt.Sprintf("%04d", year)
	}
	if month != 0 || day != 0 {
		text += fmt.Sprintf("-%02d", month)
	}
	if day != 0 {
		text += fmt.Sprintf("-%02d", day)
	}
	return text
}

func dateConventionText(calendarValue, newYearValue any) string {
	var suffix []string
	if calendar := scalarText(calendarValue); calendar != "" && calendar != "0" {
		code, err := strconv.Atoi(calendar)
		if err == nil && code >= 0 && code < len(calendarNames) {
			suffix = append(suffix, calendarNames[code])
		} else {
			suffix = append(suffix, "calendar "+calendar)
		}
	}
	if newYear := scalarText(newYearValue); newYear != "" && newYear != "0" {
		code, err := strconv.Atoi(newYear)
		if err == nil && code >= 0 && code < len(newYearNames) {
			suffix = append(suffix, newYearNames[code])
		} else {
			suffix = append(suffix, "new year "+newYear)
		}
	}
	if custom, ok := newYearValue.([]any); ok && len(custom) == 2 {
		suffix = append(suffix, fmt.Sprintf("%v-%v", custom[0], custom[1]))
	}
	if len(suffix) == 0 {
		return ""
	}
	return " (" + strings.Join(suffix, ", ") + ")"
}

func ValidateTuple(date map[string]any) error {
	value, supplied := date["dateval"]
	if !supplied {
		return nil
	}
	items, ok := value.([]any)
	if !ok || len(items) != 4 && len(items) != 8 {
		return errors.New("dateval needs four values for a single date or eight for a range/span")
	}
	if (scalarText(date["modifier"]) == "4" || scalarText(date["modifier"]) == "5") && len(items) != 8 {
		return errors.New("date range/span needs eight dateval values")
	}
	for i, item := range items {
		if i%4 == 3 {
			if _, ok := item.(bool); !ok {
				return fmt.Errorf("dateval[%d] must be a boolean dual-year flag", i)
			}
		} else {
			value, ok := item.(json.Number)
			if !ok {
				return fmt.Errorf("dateval[%d] must be an integer", i)
			}
			if _, err := value.Int64(); err != nil {
				return fmt.Errorf("dateval[%d] must be an integer", i)
			}
		}
	}
	return nil
}

func ValidateDate(date map[string]any) error {
	if err := ValidateTuple(date); err != nil {
		return err
	}
	values, _ := date["dateval"].([]any)
	compound := scalarText(date["modifier"]) == "4" || scalarText(date["modifier"]) == "5"
	if compound && len(values) != 8 {
		return errors.New("date range/span needs eight dateval values")
	}
	if !compound && len(values) == 8 {
		return errors.New("eight dateval values require a range/span modifier")
	}
	return nil
}

func nativeValue(date map[string]any) map[string]any {
	for _, key := range []string{"calendar", "modifier", "quality", "sortval"} {
		date[key] = json.Number(strconv.Itoa(date[key].(int)))
	}
	if code, ok := date["newyear"].(int); ok {
		date["newyear"] = json.Number(strconv.Itoa(code))
	} else if pair, ok := date["newyear"].([]any); ok {
		for i, value := range pair {
			pair[i] = json.Number(strconv.Itoa(value.(int)))
		}
	}
	for i, value := range date["dateval"].([]any) {
		if number, ok := value.(int); ok {
			date["dateval"].([]any)[i] = json.Number(strconv.Itoa(number))
		}
	}
	return date
}

func scalarText(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case json.Number:
		return value.String()
	}
	return ""
}

func jsonInt(value any) (int, error) { return strconv.Atoi(scalarText(value)) }

// IsNative recognizes a native Gramps date object.
func IsNative(value any) bool {
	date, ok := value.(map[string]any)
	if !ok {
		return false
	}
	_, components := date["dateval"].([]any)
	return components || date["_class"] == "Date"
}
