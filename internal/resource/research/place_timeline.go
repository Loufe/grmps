package research

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

type PlaceTimelineOptions struct {
	Filter           resource.TimelineFilter
	Descendants      bool
	MaxPlaces, Limit int
}

func (o PlaceTimelineOptions) Validate() error {
	return fault.InvalidInput(o.Filter.Validate())
}

// PlaceTimelineView is a place's timeline of the events recorded at it and, with descendants, at the places within it, and how many places were read before the boundary.
type PlaceTimelineView struct {
	Place              resource.Object `json:"place"`
	IncludeDescendants bool            `json:"include_descendants"`
	Timeline
	PlacesRead    int      `json:"places_read"`
	Boundary      []string `json:"boundary"`
	ScopeComplete bool     `json:"scope_complete"`
}

func PlaceTimeline(ctx context.Context, records *resource.Lookup, view Options, ref string, options PlaceTimelineOptions) (*PlaceTimelineView, error) {
	lookup, place, err := timelineRoot(ctx, records, view, resource.Places, ref)
	if err != nil {
		return nil, err
	}
	if err := options.Validate(); err != nil {
		return nil, err
	}
	queue := []string{place.Str("handle")}
	seen := map[string]bool{place.Str("handle"): true}
	handles := []string{}
	contexts := map[string][]TimelineContext{}
	boundary := []string{}
	visited := 0
	incoming := map[string][]resource.Reference{}
	// Breadth-first levels share batched place and backlink reads.
	for len(queue) > 0 {
		level := queue
		queue = nil
		read := []resource.Reference{}
		for _, handle := range level[:min(len(level), max(0, options.MaxPlaces-visited))] {
			read = append(read, resource.Reference{Type: resource.Places, Handle: handle})
		}
		if err := lookup.ReadIncoming(ctx, read, incoming); err != nil {
			return nil, err
		}
		for _, handle := range level {
			if visited >= options.MaxPlaces {
				boundary = append(boundary, handle)
				continue
			}
			current, err := lookup.BorrowByHandle(ctx, resource.Places, handle)
			if err != nil {
				return nil, err
			}
			visited++
			for _, ref := range incoming["places/"+handle] {
				if ref.Type == resource.Events {
					if contexts[ref.Handle] == nil {
						handles = append(handles, ref.Handle)
					}
					contexts[ref.Handle] = append(contexts[ref.Handle], TimelineContext{RecordRef: resource.RecordRef{Type: resource.Places.Singular, Handle: handle, GrampsID: current.Str("gramps_id")}, Title: current["title"]})
				}
				if options.Descendants && ref.Type == resource.Places && !seen[ref.Handle] {
					seen[ref.Handle] = true
					queue = append(queue, ref.Handle)
				}
			}
		}
	}
	events, err := lookup.CopyRecords(ctx, resource.Events, handles)
	if err != nil {
		return nil, err
	}
	for _, event := range events {
		agrees := false
		for _, context := range contexts[event.Str("handle")] {
			if context.Handle == event.Str("place") {
				agrees = true
			}
		}
		if !agrees {
			return nil, fault.Conflict(fmt.Errorf("place event %s changed location while reading; repeat the timeline", event.Str("handle")))
		}
	}
	timeline, err := recordedTimeline(ctx, lookup, events, contexts, options.Filter, options.Limit)
	if err != nil {
		return nil, err
	}
	timeline.Complete = timeline.Complete && len(boundary) == 0
	return &PlaceTimelineView{Timeline: timeline, Place: place, IncludeDescendants: options.Descendants, PlacesRead: visited, Boundary: boundary, ScopeComplete: len(boundary) == 0}, nil
}
