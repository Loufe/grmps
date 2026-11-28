package research

import (
	"cmp"
	"context"
	"slices"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

func timelineRoot(ctx context.Context, records *resource.Lookup, view Options, kind resource.Type, ref string) (*Reader, resource.Object, error) {
	lookup, err := NewReader(records, view)
	if err != nil {
		return nil, nil, err
	}
	root, err := lookup.Find(ctx, kind, ref)
	return lookup, root, err
}

// Timeline lists events in date order, undated last, each with the records that place it on the timeline, and the filters that selected them. Total counts the events the filters selected and scope_total every event in scope.
type Timeline struct {
	resource.Listing[TimelineEvent]
	ScopeTotal   int      `json:"scope_total"`
	Dates        string   `json:"dates"`
	EventClasses []string `json:"event_classes"`
	EventTypes   []string `json:"event_types"`
}

// TimelineEvent is one event on a timeline with its contexts and event category.
type TimelineEvent struct {
	*LinkedEvent
	Contexts []TimelineContext `json:"contexts"`
	Category string            `json:"category"`
}

// TimelineContext is a record that places an event on a timeline: a person or family with its native event reference, role and primary role, or a place with its title.
type TimelineContext struct {
	resource.RecordRef
	Title     any             `json:"title,omitzero"`
	Role      any             `json:"role,omitzero"`
	Reference resource.Object `json:"reference,omitzero"`
	Primary   string          `json:"primary,omitempty"`
}

// PersonTimelineView is a person's timeline of their own events and, with families, their spouse families' events.
type PersonTimelineView struct {
	Person          resource.Object `json:"person"`
	IncludeFamilies bool            `json:"include_families"`
	Timeline
}

func PersonTimeline(ctx context.Context, records *resource.Lookup, view Options, ref string, includeFamilies bool, filter resource.TimelineFilter, limit int) (*PersonTimelineView, error) {
	lookup, person, err := timelineRoot(ctx, records, view, resource.People, ref)
	if err != nil {
		return nil, err
	}
	if err := filter.Validate(); err != nil {
		return nil, err
	}
	contexts := map[string][]TimelineContext{}
	handles := []string{}
	add := func(owner resource.Object, kind resource.Type) {
		for i, ref := range resource.List(owner["event_ref_list"]) {
			handle := ref.Str("ref")
			if handle == "" {
				continue
			}
			if contexts[handle] == nil {
				handles = append(handles, handle)
			}
			contexts[handle] = append(contexts[handle], TimelineContext{RecordRef: resource.RefOf(kind, owner), Role: ref["role"], Reference: ref, Primary: resource.PrimaryEventAt(owner, i)})
		}
	}
	add(person, resource.People)
	if includeFamilies {
		families, err := lookup.CopyRecords(ctx, resource.Families, resource.HandleValues(person, "family_list"))
		if err != nil {
			return nil, err
		}
		for _, family := range families {
			add(family, resource.Families)
		}
	}
	events, err := lookup.CopyRecords(ctx, resource.Events, handles)
	if err != nil {
		return nil, err
	}
	timeline, err := recordedTimeline(ctx, lookup, events, contexts, filter, limit)
	if err != nil {
		return nil, err
	}
	return &PersonTimelineView{Person: resource.PersonSummary(person), IncludeFamilies: includeFamilies, Timeline: timeline}, nil
}

func recordedTimeline(ctx context.Context, lookup *Reader, events []resource.Object, contexts map[string][]TimelineContext, filter resource.TimelineFilter, limit int) (Timeline, error) {
	selected := []resource.Object{}
	selects := filter.Selector()
	for _, event := range events {
		if selects(event) {
			selected = append(selected, event)
		}
	}
	scopeTotal := len(events)
	events = selected
	slices.SortStableFunc(events, func(a, b resource.Object) int {
		av, ak := dates.Sort(a.Obj("date"))
		bv, bk := dates.Sort(b.Obj("date"))
		if ak != bk {
			if ak {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(av, bv), cmp.Compare(a.Str("gramps_id"), b.Str("gramps_id")), cmp.Compare(a.Str("handle"), b.Str("handle")))
	})
	total := len(events)
	if limit > 0 && len(events) > limit {
		events = events[:limit]
	}
	places := []string{}
	for _, event := range events {
		places = append(places, event.Str("place"))
	}
	if err := lookup.Batch(ctx, resource.Places, places); err != nil {
		return Timeline{}, err
	}
	if err := warmEvidence(ctx, lookup, events); err != nil {
		return Timeline{}, err
	}
	entries := []TimelineEvent{}
	for _, event := range events {
		summary, err := eventDetails(ctx, lookup, event, true)
		if err != nil {
			return Timeline{}, err
		}
		entries = append(entries, TimelineEvent{LinkedEvent: summary, Contexts: contexts[event.Str("handle")], Category: resource.EventCategory(event.Str("type"))})
	}
	return Timeline{Listing: resource.ListingOf(entries, &total, len(entries) == total), ScopeTotal: scopeTotal, Dates: filter.Dates, EventClasses: filter.Classes, EventTypes: filter.Events}, nil
}
