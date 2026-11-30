package gedcomdate

import (
	_ "embed"
	"encoding/json"
)

// Literal calendar month tokens, in GEDCOM month order. Calendars without
// their own list use Gregorian month names, matching the native date parser.
//
//go:embed calendar-months.json
var calendarMonthsJSON []byte

var calendarMonths = readCalendarMonths()

func readCalendarMonths() map[string][]string {
	var months map[string][]string
	if err := json.Unmarshal(calendarMonthsJSON, &months); err != nil {
		panic("invalid embedded GEDCOM calendar months: " + err.Error())
	}
	return months
}
