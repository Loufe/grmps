package endpoint

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

type NativeTimelineOptions struct {
	Options resource.Object
	Limit   int
	// NativeDates adds each event's stored Gramps date as date_native.
	NativeDates bool
}

func (o NativeTimelineOptions) Validate(kind resource.Type) error {
	for _, key := range []string{"keys", "skipkeys", "strip", "page"} {
		if _, found := o.Options[key]; found {
			return fault.InvalidInput(fmt.Errorf("timeline option %s is unavailable; use --keys or --limit after the complete native scope is read", key))
		}
	}
	if _, err := resource.EncodeQueryOptions(o.Options); err != nil {
		return err
	}
	if _, _, err := dates.Bounds(o.Options.Str("dates")); err != nil {
		return fault.InvalidInput(err)
	}
	// The CLI applies event selections itself, so the server never checks them.
	for _, relative := range []bool{false, true} {
		if err := nativeTimelineFilter(o.Options, relative).Validate(); err != nil {
			return err
		}
	}
	return nil
}

func optionStrings(options resource.Object, key string) []string {
	if values, ok := options[key].([]string); ok {
		return values
	}
	values, _ := options[key].([]any)
	stringsOnly := []string{}
	for _, value := range values {
		if text, ok := value.(string); ok {
			stringsOnly = append(stringsOnly, text)
		}
	}
	return stringsOnly
}

func nativeTimelineFilter(options resource.Object, relative bool) resource.TimelineFilter {
	prefix := ""
	if relative {
		prefix = "relative_"
	}
	return resource.TimelineFilter{Classes: optionStrings(options, prefix+"event_classes"), Events: optionStrings(options, prefix+"events")}
}

func expandEventClasses(ctx context.Context, client *gramps.Client, filter resource.TimelineFilter) ([]string, error) {
	values := append([]string{}, filter.Events...)
	for _, category := range filter.Classes {
		if category != "custom" {
			values = append(values, resource.EventCategoryTypes(category)...)
			continue
		}
		custom, err := resource.ReadJSON[[]string](ctx, client, "types/custom/event_types", nil, "native custom event types must be a string array")
		if err != nil {
			return nil, err
		}
		values = append(values, custom...)
	}
	slices.Sort(values)
	return slices.Compact(values), nil
}

// NativeTimeline keeps native relative/age profiles and date filtering, while
// expanding category unions explicitly and enforcing exact type selections.
// This avoids the native API's implicit Birth/Death additions and first-category
// menu limitation silently changing a requested category filter.
func NativeTimeline(ctx context.Context, client *gramps.Client, kind resource.Type, ref string, options NativeTimelineOptions) (*NativeTimelineView, error) {
	if err := options.Validate(kind); err != nil {
		return nil, err
	}
	lookup := resource.NewLookup(client)
	anchor, err := lookup.Find(ctx, kind, ref)
	if err != nil {
		return nil, err
	}
	query, err := resource.EncodeQueryOptions(options.Options)
	if err != nil {
		return nil, err
	}
	main, relative := nativeTimelineFilter(options.Options, false), nativeTimelineFilter(options.Options, true)
	// The main selection is applied locally; relative selections are expanded.
	query.Del("events")
	query.Del("event_classes")
	if len(relative.Classes)+len(relative.Events) > 0 {
		types, err := expandEventClasses(ctx, client, relative)
		if err != nil {
			return nil, err
		}
		query.Del("relative_event_classes")
		if len(types) > 0 {
			query.Set("relative_events", strings.Join(types, ","))
		} else {
			query.Set("relative_events", "Birth,Death")
		}
	}
	query.Set("pagesize", "500")
	page, err := resource.ReadCollection(ctx, client, kind.Name+"/"+url.PathEscape(anchor.Str("handle"))+"/timeline", query)
	if err != nil {
		return nil, err
	}
	selected := []resource.Object{}
	for _, entry := range page.Records {
		filter := main
		if kind == resource.People && entry.Obj("person").Str("handle") != "" && entry.Obj("person").Str("handle") != anchor.Str("handle") {
			filter = relative
		}
		if filter.Selects(entry.Str("type")) {
			selected = append(selected, entry)
		}
	}
	total := len(selected)
	if options.Limit > 0 && len(selected) > options.Limit {
		selected = selected[:options.Limit]
	}
	handles := []string{}
	for _, entry := range selected {
		handles = append(handles, entry.Str("handle"))
	}
	if err := lookup.Batch(ctx, resource.Events, handles); err != nil {
		return nil, err
	}
	for _, entry := range selected {
		event, err := lookup.ByHandle(ctx, resource.Events, entry.Str("handle"))
		if err != nil {
			return nil, err
		}
		entry["category"] = resource.EventCategory(event.Str("type"))
		if options.NativeDates && event["date"] != nil {
			entry["date_native"] = event["date"]
		}
		if event.Str("type") != entry.Str("type") {
			return nil, fault.Conflict(fmt.Errorf("timeline event %s changed type while reading; repeat the timeline", entry.Str("handle")))
		}
	}
	return &NativeTimelineView{AnchorType: kind.Singular, Anchor: anchor, Listing: resource.ListingOf(selected, &total, page.Complete && len(selected) == total), NativeTotal: page.Total, Dates: options.Options.Str("dates"), Options: options.Options}, nil
}

// NativeTimelineView is a record's native timeline: the stored record it is anchored on, the server's timeline entries the event selection kept, with each event's category, how many entries the server listed, and the options it was read with.
type NativeTimelineView struct {
	AnchorType string          `json:"anchor_type"`
	Anchor     resource.Object `json:"anchor"`
	resource.Listing[resource.Object]
	NativeTotal *int            `json:"native_total"`
	Dates       string          `json:"dates"`
	Options     resource.Object `json:"options"`
}
