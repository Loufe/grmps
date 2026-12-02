package resource

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/fault"
)

// Event categories follow the pinned Gramps standard XML menu, independent of
// localization. Custom values remain distinct from standard Unknown events.
var eventCategories = map[string][]string{
	"vital":      {"Birth", "Baptism", "Death", "Stillbirth", "Burial", "Cremation", "Adopted"},
	"family":     {"Engagement", "Marriage", "Divorce", "Annulment", "Marriage Settlement", "Marriage License", "Marriage Contract", "Marriage Banns", "Divorce Filing", "Alternate Marriage"},
	"religious":  {"Christening", "Adult Christening", "Confirmation", "First Communion", "Blessing", "Bar Mitzvah", "Bas Mitzvah", "Religion"},
	"vocational": {"Occupation", "Retirement", "Elected", "Military Service", "Ordination"},
	"academic":   {"Education", "Degree", "Graduation"},
	"travel":     {"Emigration", "Immigration", "Naturalization"},
	"legal":      {"Probate", "Will"},
	"residence":  {"Residence", "Census", "Property"},
	"other":      {"Cause Of Death", "Medical Information", "Nobility Title", "Number of Marriages", "Unknown"},
	"custom":     {},
}

// EventCategories lists the canonical native event category names.
func EventCategories() []string { return slices.Sorted(maps.Keys(eventCategories)) }

// EventCategoryTypes lists a standard category's native event types.
func EventCategoryTypes(category string) []string { return slices.Clone(eventCategories[category]) }

// EventCategory is the standard category of a native event type, or custom.
func EventCategory(kind string) string {
	for category, types := range eventCategories {
		if slices.Contains(types, kind) {
			return category
		}
	}
	return "custom"
}

type TimelineFilter struct {
	Dates           string
	Classes, Events []string
	DiscardEmpty    bool
}

func (f TimelineFilter) Validate() error {
	if _, _, err := dates.Bounds(f.Dates); err != nil {
		return fault.InvalidInput(err)
	}
	for _, category := range f.Classes {
		if _, ok := eventCategories[category]; !ok {
			return fault.InvalidInput(fmt.Errorf("unknown event category %q", category))
		}
	}
	for _, event := range f.Events {
		if strings.TrimSpace(event) == "" || strings.Contains(event, ",") {
			return fault.InvalidInput(fmt.Errorf("event type must be a nonempty comma-free native name"))
		}
	}
	return nil
}

// Selects reports whether the filter keeps events of a native type.
func (f TimelineFilter) Selects(kind string) bool {
	return len(f.Classes) == 0 && len(f.Events) == 0 || slices.Contains(f.Classes, EventCategory(kind)) || slices.Contains(f.Events, kind)
}

// Selector parses the date bounds once for a whole event list.
func (f TimelineFilter) Selector() func(Object) bool {
	start, end, err := int64(0), int64(0), error(nil)
	if f.Dates != "" {
		start, end, err = dates.Bounds(f.Dates)
	}
	return func(event Object) bool {
		if !f.Selects(event.Str("type")) {
			return false
		}
		low, high, known := dates.Interval(event.Obj("date"))
		if !known {
			return !f.DiscardEmpty && f.Dates == ""
		}
		if f.Dates == "" {
			return true
		}
		return err == nil && low <= end && high >= start
	}
}
