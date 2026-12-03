package dates

import "time"

// CompletedAgeRange gives the possible whole years elapsed between two native
// Gregorian dates. Partial dates and bounded ranges widen the result.
func CompletedAgeRange(birth, event map[string]any) (minimum, maximum int, known bool) {
	firstBirth, lastBirth, ok := ageDateBounds(birth)
	if !ok {
		return 0, 0, false
	}
	firstEvent, lastEvent, ok := ageDateBounds(event)
	if !ok || lastEvent.Before(firstBirth) {
		return 0, 0, false
	}
	return max(0, completedYears(lastBirth, firstEvent)), completedYears(firstBirth, lastEvent), true
}

func ageDateBounds(date map[string]any) (time.Time, time.Time, bool) {
	var zero time.Time
	switch scalarText(date["modifier"]) {
	case "", "0", "4", "5":
	default:
		return zero, zero, false
	}
	calendar, quality := scalarText(date["calendar"]), scalarText(date["quality"])
	if calendar != "" && calendar != "0" || quality != "" && quality != "0" || nativeNewYear(date["newyear"]) != [2]int{} || ValidateDate(date) != nil {
		return zero, zero, false
	}
	values, _ := date["dateval"].([]any)
	for i := 3; i < len(values); i += 4 {
		if values[i] == true {
			return zero, zero, false
		}
	}
	first, last, ok := Interval(date)
	if !ok || first > last || first < int64(calendarSDN(0, 1, 1, 1)) || last >= int64(calendarSDN(0, 1000000, 1, 1)) {
		return zero, zero, false
	}
	epochDay := int64(calendarSDN(0, 1970, 1, 1))
	epoch := time.Unix(0, 0).UTC()
	return epoch.AddDate(0, 0, int(first-epochDay)), epoch.AddDate(0, 0, int(last-epochDay)), true
}

func completedYears(birth, event time.Time) int {
	years := event.Year() - birth.Year()
	if event.Before(birth.AddDate(years, 0, 0)) {
		years--
	}
	return years
}
