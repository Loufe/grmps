// Package gedcomdate parses GEDCOM date values into calendar, era, written
// year and precision components, validated against the shared native date
// rules. It depends only on the dates package.
package gedcomdate

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/dates"
)

// Part is one GEDCOM date endpoint. Sign is "-" before the common era; an
// absent month or day keeps the written precision. A dual year writes the
// Julian year and the following one.
type Part struct {
	Sign     string
	Year     *int
	Month    *int
	Day      *int
	DualYear bool
}

// Date is a parsed GEDCOM date. Modifier is the GEDCOM keyword (ABT, CAL, INT,
// EST, BEF, AFT, BET, FROM, TO or "FROM TO"); Text keeps an interpretation or
// legacy phrase. A phrase-only date has no endpoints.
type Date struct {
	Raw, Modifier, Calendar, Text string
	First, Second                 *Part
}

// Parse retains calendar, era, written year and precision. Native
// validation shares the calendar rules used by typed date writes. Gramps has
// one calendar per Date, so mixed-calendar ranges remain unconverted text.
func Parse(raw string) (Date, error) {
	date := Date{Raw: raw}
	if !utf8.ValidString(raw) {
		return date, errors.New("invalid UTF-8 GEDCOM date")
	}
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "(") && strings.HasSuffix(trimmed, ")") {
		date.Text = trimmed[1 : len(trimmed)-1]
		return date, nil
	}
	if len(trimmed) > 4 && strings.EqualFold(trimmed[:4], "INT ") {
		phrase := strings.IndexByte(trimmed, '(')
		if phrase < 0 || !strings.HasSuffix(trimmed, ")") || strings.TrimSpace(trimmed[phrase+1:len(trimmed)-1]) == "" {
			return date, errors.New("GEDCOM INT date requires an interpretation phrase")
		}
		date.Modifier, date.Text = "INT", trimmed[phrase+1:len(trimmed)-1]
		trimmed = strings.TrimSpace(trimmed[4:phrase])
	}
	fields := strings.Fields(strings.ToUpper(trimmed))
	if len(fields) == 0 {
		return date, errors.New("empty GEDCOM date")
	}
	var second []string
	if date.Modifier == "" {
		switch fields[0] {
		case "BET", "FROM":
			date.Modifier = fields[0]
			separator := "AND"
			if date.Modifier == "FROM" {
				separator = "TO"
			}
			fields = fields[1:]
			if i := slices.Index(fields, separator); i >= 0 {
				second, fields = fields[i+1:], fields[:i]
				if len(second) == 0 {
					return date, errors.New("missing GEDCOM range endpoint")
				}
				if date.Modifier == "FROM" {
					date.Modifier = "FROM TO"
				}
			}
			if date.Modifier == "BET" && second == nil {
				return date, errors.New("GEDCOM BET date requires AND endpoint")
			}
		case "ABT", "CAL", "EST", "BEF", "AFT", "TO":
			date.Modifier, fields = fields[0], fields[1:]
		}
	}
	var err error
	var explicit bool
	date.First, date.Calendar, explicit, err = parsePart(fields)
	if err != nil {
		return date, err
	}
	// A calendar belongs to one endpoint, never the complete range. An
	// unmarked second endpoint is Gregorian, even after a Julian first date.
	// https://gedcom.io/specifications/FamilySearchGEDCOMv7.html#calendars-in-date-ranges-and-date-periods
	// A dual year has no calendar escape: it implies Julian dating, which
	// also applies to an unmarked other endpoint.
	if second != nil {
		var calendar string
		var secondExplicit bool
		date.Second, calendar, secondExplicit, err = parsePart(second)
		if err != nil {
			return date, err
		}
		if date.First.DualYear && !explicit && !secondExplicit {
			calendar = "Julian"
		}
		if date.Second.DualYear && !secondExplicit && !explicit {
			date.Calendar = "Julian"
		}
		if calendar != date.Calendar {
			return date, errors.New("native Gramps cannot retain mixed GEDCOM calendars in one date")
		}
	}
	if _, err := dates.ParseDate(date.Expression()); err != nil {
		return date, fmt.Errorf("invalid GEDCOM date: %w", err)
	}
	return date, nil
}

// parsePart also reports whether the endpoint has a calendar escape.
func parsePart(fields []string) (*Part, string, bool, error) {
	calendar, explicit, fields := calendarEscape(fields)
	sign := "+"
	if len(fields) > 0 {
		switch fields[len(fields)-1] {
		case "B.C.", "BC", "BCE":
			if calendar != "Gregorian" && calendar != "Julian" {
				return nil, calendar, explicit, errors.New("GEDCOM epoch is unsupported for this calendar")
			}
			sign, fields = "-", fields[:len(fields)-1]
		}
	}
	if len(fields) < 1 || len(fields) > 3 {
		return nil, calendar, explicit, errors.New("unsupported GEDCOM date expression")
	}
	yearText, secondYear, dual := strings.Cut(fields[len(fields)-1], "/")
	year, err := number(yearText, 4, 9999)
	if err != nil {
		return nil, calendar, explicit, err
	}
	if dual {
		if sign != "+" || explicit && calendar != "Julian" {
			return nil, calendar, explicit, errors.New("native Gramps dual years require the Julian calendar and a positive era")
		}
		if err := checkDualYear(year, yearText, secondYear); err != nil {
			return nil, calendar, explicit, err
		}
		calendar = "Julian"
	}
	part := &Part{Sign: sign, Year: &year, DualYear: dual}
	if len(fields) > 1 {
		month, err := monthNumber(calendar, fields[len(fields)-2], year)
		if err != nil {
			return nil, calendar, explicit, err
		}
		part.Month = &month
	}
	if len(fields) == 3 {
		day, err := number(fields[0], 2, 31)
		if err != nil {
			return nil, calendar, explicit, err
		}
		part.Day = &day
	}
	return part, calendar, explicit, nil
}

// calendarEscape removes an endpoint's leading calendar escape, returning
// its calendar (Gregorian when unmarked) and whether it was explicit.
func calendarEscape(fields []string) (string, bool, []string) {
	if len(fields) == 0 {
		return "Gregorian", false, fields
	}
	prefix, count := fields[0], 1
	if len(fields) > 1 && (prefix == "@#DFRENCH" && fields[1] == "R@" || prefix == "FRENCH" && fields[1] == "R") {
		prefix, count = "FRENCH_R", 2
	}
	calendar, ok := map[string]string{
		"GREGORIAN": "Gregorian", "@#DGREGORIAN@": "Gregorian",
		"JULIAN": "Julian", "@#DJULIAN@": "Julian",
		"HEBREW": "Hebrew", "@#DHEBREW@": "Hebrew",
		"FRENCH_R": "French Republican",
	}[prefix]
	if !ok {
		return "Gregorian", false, fields
	}
	return calendar, true, fields[count:]
}

func number(token string, maxDigits, maxValue int) (int, error) {
	if err := digits(token, maxDigits); err != nil {
		return 0, err
	}
	value, err := strconv.Atoi(token)
	if err != nil || value < 1 || value > maxValue {
		return 0, fmt.Errorf("invalid GEDCOM date component %q", token)
	}
	return value, nil
}

func digits(token string, maxDigits int) error {
	if len(token) == 0 || len(token) > maxDigits {
		return fmt.Errorf("invalid GEDCOM date component %q", token)
	}
	for _, digit := range token {
		if digit < '0' || digit > '9' {
			return fmt.Errorf("unsupported GEDCOM date component %q", token)
		}
	}
	return nil
}

// checkDualYear checks that an abbreviated or complete second year of up to
// four digits follows the first, such as 1699/00 or 1648/9.
func checkDualYear(year int, yearText, secondYear string) error {
	if err := digits(secondYear, 4); err != nil {
		return err
	}
	second, err := dates.DualYear(year, yearText, secondYear)
	if err != nil || second > 9999 {
		return errors.New("GEDCOM dual years must be consecutive")
	}
	return nil
}

func monthNumber(calendar, token string, year int) (int, error) {
	months := calendarMonths[calendar]
	if months == nil {
		months = calendarMonths["Gregorian"]
	}
	month := slices.Index(months, token) + 1
	if month == 0 {
		return 0, errors.New("unsupported GEDCOM calendar or month")
	}
	// Gramps numbers common-year Adar as 6; GEDCOM 7 calls it ADS.
	if calendar == "Hebrew" && month == 7 && !dates.HebrewLeap(year) {
		month = 6
	}
	return month, nil
}

// Expression writes parsed components in the shared native date
// parser's syntax. Callers retain Raw separately, including an INT phrase.
func (date Date) Expression() string {
	part := func(date *Part) string {
		year, month, day := *date.Year, 0, 0
		if date.DualYear {
			year++
		}
		if date.Month != nil {
			month = *date.Month
		}
		if date.Day != nil {
			day = *date.Day
		}
		return strings.TrimPrefix(date.Sign, "+") + dates.EndpointText(year, month, day, date.DualYear)
	}
	prefix := map[string]string{"": "", "ABT": "about ", "CAL": "calculated ", "INT": "calculated ", "EST": "estimated ", "BEF": "before ", "AFT": "after ", "BET": "between ", "FROM": "from ", "TO": "to ", "FROM TO": "from "}[date.Modifier]
	text := prefix + part(date.First)
	if date.Second != nil {
		join := " and "
		if date.Modifier == "FROM TO" {
			join = " to "
		}
		text += join + part(date.Second)
	}
	return text + " (" + date.Calendar + ")"
}
