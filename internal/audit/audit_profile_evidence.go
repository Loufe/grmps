package audit

import (
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

// primaryEvidence yields citations on the event or on the person's participation.
// The same citation may appear on both, or on repeated references.
func (d *auditData) primaryEvidence(person resource.Object, types ...string) iter.Seq2[resource.Object, string] {
	return func(yield func(resource.Object, string) bool) {
		for _, ref := range resource.List(person["event_ref_list"]) {
			if ref.Str("role") != "Primary" {
				continue
			}
			event := d.get(resource.Events, ref.Str("ref"))
			if !slices.Contains(types, event.Str("type")) {
				continue
			}
			for _, record := range []resource.Object{event, ref} {
				for _, handle := range resource.HandleValues(record, "citation_list") {
					if !yield(event, handle) {
						return
					}
				}
			}
		}
	}
}

func (d *auditData) evidenceRefs(kind resource.Type, handles []string) []resource.RecordRef {
	slices.Sort(handles)
	refs := make([]resource.RecordRef, 0, len(handles))
	for _, handle := range slices.Compact(handles) {
		refs = append(refs, resource.RefOf(kind, d.get(kind, handle)))
	}
	return refs
}

// Walk each family's children once. Only an inspected child's own events
// can supply leads, even when a sibling shares the same parent family.
func checkParentageUncited(r *auditReporter, family resource.Object, add findingAdder) error {
	reported := map[string]bool{}
	for _, child := range resource.List(family["child_ref_list"]) {
		father := family.Str("father_handle") != "" && child.Str("frel") == "Birth"
		mother := family.Str("mother_handle") != "" && child.Str("mrel") == "Birth"
		if !father && !mother || len(resource.HandleValues(child, "citation_list")) != 0 {
			continue
		}
		key := auditKey(resource.People, child.Str("ref"))
		person := r.data.records[key]
		if reported[key] || !r.data.inspect[key] || !slices.Contains(resource.HandleValues(person.Record, "parent_family_list"), family.Str("handle")) {
			continue
		}
		var events, citations []string
		for event, citation := range r.data.primaryEvidence(person.Record, "Birth", "Baptism", "Christening") {
			events = append(events, event.Str("handle"))
			citations = append(citations, citation)
		}
		if len(events) == 0 {
			continue
		}
		reported[key] = true
		details := resource.Object{
			"father_birth_link": father, "mother_birth_link": mother, "family_citation_count": len(resource.HandleValues(family, "citation_list")),
			"events": r.data.evidenceRefs(resource.Events, events), "citations": r.data.evidenceRefs(resource.Citations, citations),
		}
		if err := add("child_ref_list", details, person, resource.RecordSnapshot{Type: resource.Families, Record: family}); err != nil {
			return err
		}
	}
	return nil
}

// Compare descriptions only within a single person's dated residences at
// one place with one shared citation. Never join groups transitively.
func checkResidenceOverlap(r *auditReporter, person resource.Object, add findingAdder) error {
	type observation struct{ place, date, citation string }
	groups := map[observation]map[string]resource.Object{}
	for event, citation := range r.data.primaryEvidence(person, "Residence") {
		date, place := event.Obj("date"), event.Str("place")
		if strings.TrimSpace(place) == "" || dates.TextOnly(date) || dates.Year(date) == 0 {
			continue
		}
		key := observation{place, dates.DateText(date), citation}
		if groups[key] == nil {
			groups[key] = map[string]resource.Object{}
		}
		groups[key][event.Str("handle")] = event
	}

	// Several citations shared by the same events yield a single finding.
	type overlap struct {
		events, citations []string
	}
	matches := map[string]overlap{}
	for key, group := range groups {
		if len(group) < 2 || !differentResidences(group) {
			continue
		}
		handles := slices.Sorted(maps.Keys(group))
		id, err := resource.Digest(handles)
		if err != nil {
			return err
		}
		matches[id] = overlap{handles, append(matches[id].citations, key.citation)}
	}
	for _, match := range matches {
		records := make([]resource.RecordSnapshot, 0, len(match.events)+1)
		for _, handle := range match.events {
			records = append(records, r.data.records[auditKey(resource.Events, handle)])
		}
		records = append(records, resource.RecordSnapshot{Type: resource.People, Record: person})
		details := resource.Object{"place_handle": records[0].Record.Str("place"), "citations": r.data.evidenceRefs(resource.Citations, match.citations)}
		if err := add("event_ref_list", details, records...); err != nil {
			return err
		}
	}
	return nil
}

func differentResidences(group map[string]resource.Object) bool {
	var first resource.Object
	different := false
	for _, event := range group {
		if first == nil {
			first = event
			continue
		}
		if !dates.SameStructuredDate(first.Obj("date"), event.Obj("date")) {
			return false
		}
		different = different || strings.TrimSpace(first.Str("description")) != strings.TrimSpace(event.Str("description"))
	}
	return different
}
