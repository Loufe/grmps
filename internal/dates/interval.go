package dates

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

func Bounds(text string) (int64, int64, error) {
	start, end := int64(math.MinInt64), int64(math.MaxInt64)
	if text == "" {
		return start, end, nil
	}
	parts := strings.Split(text, "-")
	if len(parts) != 2 || parts[0] == "" && parts[1] == "" {
		return 0, 0, fmt.Errorf("--dates needs Y/M/D-Y/M/D, Y/M/D- or -Y/M/D")
	}
	parse := func(value string) (int64, error) {
		items := strings.Split(value, "/")
		if len(items) != 3 {
			return 0, fmt.Errorf("--dates boundaries need Gregorian Y/M/D")
		}
		values := []int{}
		for _, item := range items {
			n, err := strconv.Atoi(item)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("--dates needs positive Gregorian date components")
			}
			values = append(values, n)
		}
		date, err := ParseDate(fmt.Sprintf("%04d-%02d-%02d", values[0], values[1], values[2]))
		if err != nil {
			return 0, err
		}
		return strconv.ParseInt(scalarText(date["sortval"]), 10, 64)
	}
	var err error
	if parts[0] != "" {
		start, err = parse(parts[0])
		if err != nil {
			return 0, 0, err
		}
	}
	if parts[1] != "" {
		end, err = parse(parts[1])
		if err != nil {
			return 0, 0, err
		}
	}
	if end < start {
		return 0, 0, fmt.Errorf("--dates ends before it starts")
	}
	return start, end, nil
}

// Interval retains partial precision and open modifiers. Ranges/spans
// overlap a selected interval; text/unknown years cannot establish a date match.
func Interval(date map[string]any) (int64, int64, bool) {
	if TextOnly(date) {
		return 0, 0, false
	}
	values, _ := date["dateval"].([]any)
	if len(values) < 4 {
		return 0, 0, false
	}
	calendar, _ := strconv.Atoi(scalarText(date["calendar"]))
	newYear := nativeNewYear(date["newyear"])
	if calendar < 0 || calendar >= len(calendarNames) {
		return 0, 0, false
	}
	low, high, known := datePartInterval(values[:4], calendar, newYear)
	if !known {
		return 0, 0, false
	}
	switch scalarText(date["modifier"]) {
	case "1":
		low, high = math.MinInt64, low-1
	case "2":
		low, high = high+1, math.MaxInt64
	case "4", "5":
		if len(values) != 8 {
			return 0, 0, false
		}
		_, stop, known := datePartInterval(values[4:], calendar, newYear)
		if !known {
			return 0, 0, false
		}
		high = stop
	case "7":
		high = math.MaxInt64
	case "8":
		low = math.MinInt64
	}
	return low, high, true
}

func datePartInterval(items []any, calendar int, newYear [2]int) (int64, int64, bool) {
	day, _ := jsonInt(items[0])
	month, _ := jsonInt(items[1])
	year, _ := jsonInt(items[2])
	if year == 0 {
		return 0, 0, false
	}
	cal := calendar
	if items[3] == true {
		cal = 1
	}
	months := []int{month}
	if month == 0 {
		months = []int{}
		count := 12
		if cal == 2 || cal == 3 {
			count = 13
		}
		for m := 1; m <= count; m++ {
			// An unknown month can only be one that contains the known day.
			if calendarMonthDays(cal, year, m) >= max(1, day) {
				months = append(months, m)
			}
		}
	}
	low, high := int64(math.MaxInt64), int64(math.MinInt64)
	for _, m := range months {
		days := calendarMonthDays(cal, year, m)
		if days < 1 {
			return 0, 0, false
		}
		first, last := day, day
		if day == 0 {
			first, last = 1, days
		}
		if first < 1 || last > days {
			return 0, 0, false
		}
		lo := int64(calendarSDN(cal, year+newYearAdjustment(newYear, m, first), m, first))
		hi := int64(calendarSDN(cal, year+newYearAdjustment(newYear, m, last), m, last))
		// A historical new year inside a partial month wraps the written
		// year. Include both sides of that boundary rather than assuming
		// the first and last day are its chronological extrema.
		if lo > hi {
			for d := first; d <= last; d++ {
				serial := int64(calendarSDN(cal, year+newYearAdjustment(newYear, m, d), m, d))
				low, high = min(low, serial), max(high, serial)
			}
		} else {
			low, high = min(low, lo), max(high, hi)
		}
	}
	return low, high, low <= high
}

func Sort(date map[string]any) (int64, bool) {
	if TextOnly(date) {
		return 0, false
	}
	newYear := nativeNewYear(date["newyear"])
	if value := scalarText(date["sortval"]); value != "" && value != "0" && newYear == [2]int{} {
		sort, err := strconv.ParseInt(value, 10, 64)
		if err == nil {
			return sort, true
		}
	}
	values, _ := date["dateval"].([]any)
	if len(values) < 3 {
		return 0, false
	}
	year, err := jsonInt(values[2])
	if err != nil || year == 0 {
		return 0, false
	}
	month, _ := jsonInt(values[1])
	day, _ := jsonInt(values[0])
	calendar, _ := strconv.Atoi(scalarText(date["calendar"]))
	if calendar < 0 || calendar >= len(calendarNames) {
		return 0, false
	}
	if len(values) >= 4 && values[3] == true {
		calendar = 1
	}
	year += newYearAdjustment(newYear, month, day)
	return int64(calendarSDN(calendar, year, max(1, month), max(1, day))), true
}

// GregorianYear finds the Gregorian year containing a native serial day.
func GregorianYear(serial int64) (int, bool) {
	if serial < int64(calendarSDN(0, 1, 1, 1)) || serial >= int64(calendarSDN(0, 1000000, 1, 1)) {
		return 0, false
	}
	lo, hi := 1, 1000000
	for lo+1 < hi {
		mid := lo + (hi-lo)/2
		if int64(calendarSDN(0, mid, 1, 1)) <= serial {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo, true
}
