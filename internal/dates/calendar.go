package dates

import "slices"

// Calendar arithmetic follows Gramps gen/lib/gcalendar.py, using its
// serial-day epochs and month numbering.
// Copyright (C) 2000-2006 Donald N. Allingham. GPL-2.0-or-later.
// https://github.com/gramps-project/gramps/blob/v6.0.8/gramps/gen/lib/gcalendar.py

var calendarNames = []string{"Gregorian", "Julian", "Hebrew", "French Republican", "Persian", "Islamic", "Swedish"}
var newYearNames = []string{"Jan1", "Mar1", "Mar25", "Sep1"}

func floorDiv(a, b int) int {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

func floorMod(a, b int) int { return a - floorDiv(a, b)*b }

func calendarSDN(calendar, year, month, day int) int {
	switch calendar {
	case 0, 1:
		if year < 0 {
			year++ // Gramps has no year zero in Gregorian/Julian dates.
		}
		a := (14 - month) / 12
		y, m := year+4800-a, month+12*a-3
		base := day + (153*m+2)/5 + 365*y + floorDiv(y, 4)
		if calendar == 1 {
			return base - 32083
		}
		return base - floorDiv(y, 100) + floorDiv(y, 400) - 32045
	case 2:
		start, end := hebrewYearStart(year), hebrewYearStart(year+1)
		switch month {
		case 1:
			return start + day - 1
		case 2:
			return start + day + 29
		case 3:
			if end-start == 355 || end-start == 385 {
				return start + day + 59
			}
			return start + day + 58
		case 4, 5, 6:
			adar := 29
			if HebrewLeap(year) {
				adar = 59
			}
			return end + day - adar - map[int]int{4: 237, 5: 208, 6: 178}[month]
		default:
			return end + day - map[int]int{7: 207, 8: 178, 9: 148, 10: 119, 11: 89, 12: 60, 13: 30}[month]
		}
	case 3:
		return floorDiv(year*1461, 4) + (month-1)*30 + day + 2375474
	case 4:
		epbase := year - 474
		if year < 0 {
			epbase = year - 473
		}
		epyear := 474 + floorMod(epbase, 2820)
		months := (month - 1) * 31
		if month > 7 {
			months = (month-1)*30 + 6
		}
		return months + floorDiv(epyear*682-110, 2816) + (epyear-1)*365 + day + floorDiv(epbase, 2820)*1029983 + 1948320
	case 5:
		return day + (59*(month-1)+1)/2 + (year-1)*354 + floorDiv(3+11*year, 30) + 1948439
	case 6:
		stamp := year*10000 + month*100 + day
		if stamp >= 17530301 {
			return calendarSDN(0, year, month, day)
		}
		serial := calendarSDN(1, year, month, day)
		if stamp >= 17000301 && stamp <= 17120230 {
			serial--
		}
		return serial
	default:
		return 0
	}
}

// HebrewLeap reports whether a Hebrew year has thirteen months.
func HebrewLeap(year int) bool {
	return floorMod(7*year+1, 19) < 7
}

func hebrewYearStart(year int) int {
	const partsDay = 25920
	const partsMonth = 29*partsDay + 13753
	offsets := [...]int{0, 12, 24, 37, 49, 61, 74, 86, 99, 111, 123, 136, 148, 160, 173, 185, 197, 210, 222}
	cycle, offset := floorDiv(year-1, 19), floorMod(year-1, 19)
	parts := 31524 + (cycle*235+offsets[offset])*partsMonth
	day, remaining := floorDiv(parts, partsDay), floorMod(parts, partsDay)
	weekday := floorMod(day, 7)
	if remaining >= 18*1080 || !HebrewLeap(year) && weekday == 2 && remaining >= 9*1080+204 || HebrewLeap(year-1) && weekday == 1 && remaining >= 15*1080+589 {
		day++
		weekday = (weekday + 1) % 7
	}
	if weekday == 0 || weekday == 3 || weekday == 5 {
		day++
	}
	return day + 347997
}

func calendarMonthDays(calendar, year, month int) int {
	maxMonth := 12
	if calendar == 2 || calendar == 3 {
		maxMonth = 13
	}
	if month < 1 || month > maxMonth || calendar == 2 && month == 7 && !HebrewLeap(year) {
		return 0
	}
	nextYear, nextMonth := year, month+1
	if calendar == 2 && month == 6 && !HebrewLeap(year) {
		nextMonth = 8
	}
	if month == maxMonth {
		nextYear, nextMonth = year+1, 1
		if nextYear == 0 && (calendar == 0 || calendar == 1 || calendar == 4 || calendar == 6) {
			nextYear = 1
		}
	}
	return calendarSDN(calendar, nextYear, nextMonth, 1) - calendarSDN(calendar, year, month, 1)
}

// newYearStarts holds the (month, day) on which each coded Gramps new year
// begins; Jan1 is {0, 0}, which never adjusts the year.
var newYearStarts = [][2]int{{0, 0}, {3, 1}, {3, 25}, {9, 1}}

// validNewYearStart accepts a custom Gramps new-year day: a real month and a
// day it can contain, including 29 February.
func validNewYearStart(month, day int) bool {
	return month >= 1 && month <= 12 && day >= 1 && day <= calendarMonthDays(0, 2000, month)
}

// nativeNewYear reads a stored Gramps new year: a code indexing newYearNames or
// a custom [month, day] pair. Unrecognized values do not adjust the year.
func nativeNewYear(value any) [2]int {
	if custom, ok := value.([]any); ok {
		if len(custom) != 2 {
			return [2]int{}
		}
		month, monthErr := jsonInt(custom[0])
		day, dayErr := jsonInt(custom[1])
		if monthErr != nil || dayErr != nil || !validNewYearStart(month, day) {
			return [2]int{}
		}
		return [2]int{month, day}
	}
	code, err := jsonInt(value)
	if err != nil || code < 0 || code >= len(newYearStarts) {
		return [2]int{}
	}
	return newYearStarts[code]
}

// newYearAdjustment follows Gramps Date._adjust_newyear: a written date on or
// after the new-year day belongs to the previous historical year.
func newYearAdjustment(start [2]int, month, day int) int {
	if start == [2]int{} {
		return 0
	}
	if month > start[0] || month == start[0] && day >= start[1] {
		return -1
	}
	return 0
}

// Calendars lists native Gramps calendar names in code order.
func Calendars() []string { return slices.Clone(calendarNames) }

// NewYears lists native Gramps new-year names in code order.
func NewYears() []string { return slices.Clone(newYearNames) }
