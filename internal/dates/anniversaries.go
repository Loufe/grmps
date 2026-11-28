package dates

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

type AnniversaryOptions struct {
	On, Day, Dates, AsOf, Timezone string
	Month                          int
}

type AnniversarySelection struct {
	Dates    string
	AsOf     time.Time
	Timezone string
}

var anniversaryMask = regexp.MustCompile(`^(\*|[0-9]{1,6})/(\*|[0-9]{1,2})/(\*|[0-9]{1,2})$`)

// AnniversaryDates checks an anniversary --dates selector: inclusive
// Gregorian Y/M/D-Y/M/D boundaries, or a Y/M/D mask with * components.
func AnniversaryDates(text string) error {
	if strings.Contains(text, "-") {
		_, _, err := Bounds(text)
		return err
	}
	parts := anniversaryMask.FindStringSubmatch(text)
	if parts == nil {
		return errors.New("dates require Y/M/D with numeric or * components, or inclusive Gregorian Y/M/D-Y/M/D boundaries")
	}
	var mask [3]int
	for i, part := range parts[1:] {
		if part == "*" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 1 || i == 1 && n > 12 || i == 2 && n > 31 {
			return errors.New("invalid Gregorian date-mask component")
		}
		mask[i] = n
	}
	if year, month, day := mask[0], mask[1], mask[2]; month != 0 && day != 0 {
		if year == 0 {
			year = 2000
		}
		if _, err := ParseDate(fmt.Sprintf("%04d-%02d-%02d", year, month, day)); err != nil {
			return err
		}
	}
	return nil
}

func SelectAnniversaries(options AnniversaryOptions, now time.Time, defaultToday bool) (AnniversarySelection, error) {
	location := time.Local
	var err error
	if options.Timezone != "" {
		location, err = time.LoadLocation(options.Timezone)
		if err != nil {
			return AnniversarySelection{}, errors.New("unknown IANA timezone")
		}
	}
	asOf := now.In(location)
	parseDay := func(text string) (time.Time, error) {
		day, err := time.ParseInLocation("2006-01-02", text, location)
		if err != nil || day.Year() < 1 {
			return day, errors.New("date requires a positive Gregorian YYYY-MM-DD")
		}
		return day, nil
	}
	if options.AsOf != "" {
		asOf, err = parseDay(options.AsOf)
		if err != nil {
			return AnniversarySelection{}, err
		}
	}
	selectors := 0
	for _, selected := range []bool{options.On != "", options.Day != "", options.Dates != "", options.Month != 0} {
		if selected {
			selectors++
		}
	}
	if selectors > 1 {
		return AnniversarySelection{}, errors.New("choose only one of --on, --day, --month or --dates")
	}
	selection := AnniversarySelection{Dates: options.Dates, AsOf: asOf, Timezone: location.String()}
	switch {
	case options.On != "":
		day, err := parseDay(options.On)
		if err != nil {
			return selection, err
		}
		selection.Dates = fmt.Sprintf("*/%d/%d", day.Month(), day.Day())
		if options.AsOf == "" {
			selection.AsOf = day
		}
	case options.Day != "":
		day, err := time.Parse("2006-01-02", "2000-"+options.Day)
		if err != nil {
			return selection, errors.New("--day requires a valid MM-DD (including 02-29)")
		}
		selection.Dates = fmt.Sprintf("*/%d/%d", day.Month(), day.Day())
	case options.Month != 0:
		if options.Month < 1 || options.Month > 12 {
			return selection, errors.New("month must be 1–12")
		}
		selection.Dates = fmt.Sprintf("*/%d/*", options.Month)
	case selection.Dates == "" && defaultToday:
		selection.Dates = fmt.Sprintf("*/%d/%d", asOf.Month(), asOf.Day())
	}
	if selection.Dates != "" {
		if err := AnniversaryDates(selection.Dates); err != nil {
			return selection, err
		}
	}
	return selection, nil
}
