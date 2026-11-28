package collection

import "github.com/Loufe/grmps/internal/dates"

// Display renders a date for reading as its native Gramps form. It is not
// an import conversion: dates that convert only lossily or not at all keep
// their stored text.
func (d Date) Display() string {
	native, reason, err := d.Native()
	if err != nil || reason != "" {
		return d.Raw
	}
	return dates.DateText(native)
}
