package review

import (
	"context"
	"maps"
	"slices"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/resource"
)

// warmPersonReviews batch-reads every record a set of person reviews renders:
// linked families, their members, person and family events, places and notes.
// Citations are counted from handle lists and never read.
func warmPersonReviews(ctx context.Context, l *resource.Lookup, people []resource.Object) error {
	familyHandles, eventHandles, noteHandles := []string{}, []string{}, []string{}
	for _, person := range people {
		familyHandles = append(familyHandles, resource.HandleValues(person, "parent_family_list")...)
		familyHandles = append(familyHandles, resource.HandleValues(person, "family_list")...)
		eventHandles = append(eventHandles, resource.ReferenceHandles(person, "event_ref_list")...)
		noteHandles = append(noteHandles, resource.HandleValues(person, "note_list")...)
	}
	families, err := l.CopyRecords(ctx, resource.Families, familyHandles)
	if err != nil {
		return err
	}
	members := []string{}
	for _, family := range families {
		members = append(members, family.Str("father_handle"), family.Str("mother_handle"))
		eventHandles = append(eventHandles, resource.ReferenceHandles(family, "event_ref_list")...)
	}
	if err := l.Batch(ctx, resource.People, members); err != nil {
		return err
	}
	events, err := l.CopyRecords(ctx, resource.Events, eventHandles)
	if err != nil {
		return err
	}
	places := []string{}
	for _, event := range events {
		places = append(places, event.Str("place"))
	}
	if err := l.Batch(ctx, resource.Places, places); err != nil {
		return err
	}
	return l.Batch(ctx, resource.Notes, noteHandles)
}

// PersonReview is one person's profile digest: the person's summary, then names, events, families and notes with how complete each section is, open tasks and, with an audit, the person's findings.
type PersonReview struct {
	Summary          resource.Object                   `json:",embed"`
	Citations        citationCounts                    `json:"citations"`
	Names            []nameRow                         `json:"names"`
	Events           []eventRow                        `json:"events"`
	Families         []familyRow                       `json:"families"`
	Notes            []resource.NoteExcerpt            `json:"notes"`
	UncitedEvents    int                               `json:"uncited_events"`
	SectionStatus    map[string]resource.SectionCount  `json:"section_status"`
	SectionsComplete bool                              `json:"sections_complete"`
	Tasks            resource.Listing[resource.Object] `json:"tasks"`
	Findings         *audit.Report                     `json:"findings,omitempty"`
}

// citationCounts counts distinct citation handles by what they support: the person record and everything on it but event references, the listed events and the references to them, the parent families and the person's child references, and the person's own families. A citation supporting several counts once in each.
type citationCounts struct {
	Person    int `json:"person"`
	Events    int `json:"events"`
	Parentage int `json:"parentage"`
	Families  int `json:"families"`
}

// personLevelCitations lists the person's fields, besides the record and its names, that carry citations.
var personLevelCitations = []string{"attribute_list", "address_list", "person_ref_list", "lds_ord_list", "media_list"}

// nameRow is one of a person's names with its evidence and note counts.
type nameRow struct {
	Name      string `json:"name"`
	Type      any    `json:"type"`
	Primary   bool   `json:"primary"`
	Nickname  any    `json:"nickname"`
	Citations int    `json:"citations"`
	Notes     int    `json:"notes"`
}

// eventRow is an event an owner references: the owner, the event and its place, the reference and its role, the primary vital it fills, and citation and note counts.
type eventRow struct {
	Owner              string          `json:"owner"`
	GrampsID           string          `json:"gramps_id"`
	Handle             string          `json:"handle"`
	Type               any             `json:"type"`
	Date               any             `json:"date"`
	DateNative         any             `json:"date_native,omitempty"`
	Description        any             `json:"description"`
	Place              string          `json:"place,omitempty"`
	Role               any             `json:"role"`
	Primary            string          `json:"primary,omitempty"`
	Reference          resource.Object `json:"reference"`
	Citations          int             `json:"citations"`
	ReferenceCitations int             `json:"reference_citations"`
	CitationCount      int             `json:"citation_count"`
	Notes              int             `json:"notes"`
	Uncited            bool            `json:"uncited"`
}

// familyRow is a parent or spouse family: its relationship, members and children, its citations and, as a parent family, the person's child reference.
type familyRow struct {
	GrampsID     string `json:"gramps_id"`
	Handle       string `json:"handle"`
	Relation     string `json:"relation"`
	Relationship any    `json:"relationship"`
	Father       string `json:"father,omitempty"`
	Mother       string `json:"mother,omitempty"`
	Children     int    `json:"children"`
	Citations    int    `json:"citations"`
	*childReference
}

// childReference is the person's reference as a child of a parent family: its citations and the relationship to each parent.
type childReference struct {
	ChildReferenceCitations int `json:"child_reference_citations"`
	FatherRelationship      any `json:"father_relationship"`
	MotherRelationship      any `json:"mother_relationship"`
}

// personReview renders one compact profile-quality digest from records
// warmed by warmPersonReviews. Names and family headers remain compact;
// event rows retain complete native participation metadata, and native dates
// when nativeDates is set.
func personReview(ctx context.Context, l *resource.Lookup, person resource.Object, nativeDates bool) (PersonReview, error) {
	personCitations, eventCitations, parentage, families := citationSet{}, citationSet{}, citationSet{}, citationSet{}
	personCitations.add(person)
	review := PersonReview{Summary: resource.PersonSummary(person), Names: []nameRow{reviewName(person.Obj("primary_name"), true, personCitations)}, SectionsComplete: true}
	for _, name := range resource.List(person["alternate_names"]) {
		review.Names = append(review.Names, reviewName(name, false, personCitations))
	}
	for _, field := range personLevelCitations {
		for _, item := range resource.List(person[field]) {
			personCitations.add(item)
		}
	}
	var err error
	if review.Events, err = reviewEvents(ctx, l, person, nativeDates, eventCitations); err != nil {
		return PersonReview{}, err
	}
	review.Families = []familyRow{}
	parentFamilies := resource.HandleValues(person, "parent_family_list")
	for _, handle := range append(slices.Clone(parentFamilies), resource.HandleValues(person, "family_list")...) {
		family, err := l.ByHandle(ctx, resource.Families, handle)
		if err != nil {
			return PersonReview{}, err
		}
		parent, familyCitations := slices.Contains(parentFamilies, handle), families
		if parent {
			familyCitations = parentage
		}
		row, err := reviewFamily(ctx, l, person, family, parent, familyCitations)
		if err != nil {
			return PersonReview{}, err
		}
		review.Families = append(review.Families, row)
		familyEvents, err := reviewEvents(ctx, l, family, nativeDates, eventCitations)
		if err != nil {
			return PersonReview{}, err
		}
		review.Events = append(review.Events, familyEvents...)
	}
	review.Notes = []resource.NoteExcerpt{}
	for _, handle := range resource.HandleValues(person, "note_list") {
		note, err := l.ByHandle(ctx, resource.Notes, handle)
		if err != nil {
			return PersonReview{}, err
		}
		review.Notes = append(review.Notes, resource.ExcerptOf(note))
	}
	for _, event := range review.Events {
		if event.Uncited {
			review.UncitedEvents++
		}
	}
	review.Citations = citationCounts{Person: len(personCitations), Events: len(eventCitations), Parentage: len(parentage), Families: len(families)}
	review.SectionStatus = map[string]resource.SectionCount{}
	for section, rows := range map[string]int{"names": len(review.Names), "events": len(review.Events), "families": len(review.Families), "notes": len(review.Notes)} {
		review.SectionStatus[section] = resource.SectionCount{Count: rows, Total: &rows, Complete: true}
	}
	return review, nil
}

type citationSet map[string]struct{}

// add gathers a record's citation handles and returns its own distinct count.
func (s citationSet) add(record resource.Object) int {
	handles := resource.HandleValues(record, "citation_list")
	for _, handle := range handles {
		s[handle] = struct{}{}
	}
	return len(handles)
}

func reviewName(name resource.Object, primary bool, citations citationSet) nameRow {
	return nameRow{Name: resource.NameText(name), Type: name["type"], Primary: primary, Nickname: name["nick"], Citations: citations.add(name), Notes: len(resource.HandleValues(name, "note_list"))}
}

// reviewEvents lists an owner's referenced events with their role, primary
// vital selection and citation counts on the event and its reference.
func reviewEvents(ctx context.Context, l *resource.Lookup, owner resource.Object, nativeDates bool, citations citationSet) ([]eventRow, error) {
	rows := []eventRow{}
	for i, ref := range resource.List(owner["event_ref_list"]) {
		event, err := l.ByHandle(ctx, resource.Events, ref.Str("ref"))
		if err != nil {
			return nil, err
		}
		metadata, err := resource.Clone(ref)
		if err != nil {
			return nil, err
		}
		eventEvidence := citationSet{}
		eventCitations, referenceCitations := eventEvidence.add(event), eventEvidence.add(ref)
		maps.Copy(citations, eventEvidence)
		row := eventRow{Owner: owner.Str("gramps_id"), GrampsID: event.Str("gramps_id"), Handle: event.Str("handle"), Type: event["type"], Date: resource.Events.Summary().Of(event)["date"], Description: event["description"], Role: ref["role"], Primary: resource.PrimaryEventAt(owner, i), Reference: metadata, Citations: eventCitations, ReferenceCitations: referenceCitations, CitationCount: len(eventEvidence), Notes: len(resource.HandleValues(event, "note_list"))}
		if nativeDates {
			row.DateNative = event["date"]
		}
		if handle := event.Str("place"); handle != "" {
			place, err := l.ByHandle(ctx, resource.Places, handle)
			if err != nil {
				return nil, err
			}
			row.Place = resource.PlaceName(place)
		}
		row.Uncited = row.CitationCount == 0
		rows = append(rows, row)
	}
	return rows, nil
}

// reviewFamily summarizes a parent or spouse family. Relationship evidence
// counts the family's citations and, for a parent family, the person's own
// child-reference citations.
func reviewFamily(ctx context.Context, l *resource.Lookup, person, family resource.Object, parent bool, citations citationSet) (familyRow, error) {
	row := familyRow{GrampsID: family.Str("gramps_id"), Handle: family.Str("handle"), Relation: "spouse", Relationship: family["type"], Children: len(resource.List(family["child_ref_list"])), Citations: citations.add(family)}
	if parent {
		row.Relation = "parents"
		for _, ref := range resource.List(family["child_ref_list"]) {
			if ref.Str("ref") == person.Str("handle") {
				row.childReference = &childReference{ChildReferenceCitations: citations.add(ref), FatherRelationship: ref["frel"], MotherRelationship: ref["mrel"]}
			}
		}
	}
	for _, role := range []string{"father", "mother"} {
		handle := family.Str(role + "_handle")
		if handle == "" {
			continue
		}
		member, err := l.ByHandle(ctx, resource.People, handle)
		if err != nil {
			return familyRow{}, err
		}
		described := member.Str("gramps_id") + " " + resource.NameText(member.Obj("primary_name"))
		if role == "father" {
			row.Father = described
		} else {
			row.Mother = described
		}
	}
	return row, nil
}
