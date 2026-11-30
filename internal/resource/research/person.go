package research

import (
	"context"
	"slices"

	"github.com/Loufe/grmps/internal/resource"
)

func warmEvidence(ctx context.Context, lookup *Reader, records []resource.Object) error {
	return warmEvidenceWithSources(ctx, lookup, records, nil, true)
}

func warmEvidenceWithSources(ctx context.Context, lookup *Reader, records []resource.Object, sourceHandles []string, withCitations bool) error {
	citationHandles, noteHandles := []string{}, []string{}
	for _, record := range records {
		if withCitations && lookup.evidenceLevel() != "none" {
			citationHandles = append(citationHandles, resource.HandleValues(record, "citation_list")...)
		}
		if lookup.view.Has("notes") {
			noteHandles = append(noteHandles, resource.HandleValues(record, "note_list")...)
		}
	}
	citations, err := lookup.BorrowRecords(ctx, resource.Citations, citationHandles)
	if err != nil {
		return err
	}
	for _, citation := range citations {
		if lookup.includesSources() {
			sourceHandles = append(sourceHandles, citation.Str("source_handle"))
		}
	}
	sources, err := lookup.BorrowRecords(ctx, resource.Sources, sourceHandles)
	if err != nil {
		return err
	}
	repoHandles := []string{}
	for _, source := range sources {
		if lookup.evidenceLevel() == "repositories" {
			repoHandles = append(repoHandles, resource.ReferenceHandles(source, "reporef_list")...)
		}
	}
	if err := lookup.Batch(ctx, resource.Repositories, repoHandles); err != nil {
		return err
	}
	return lookup.Batch(ctx, resource.Notes, noteHandles)
}

func evidenceDetails(ctx context.Context, lookup *Reader, record resource.Object) ([]resource.Object, error) {
	details := []resource.Object{}
	if lookup.evidenceLevel() == "none" {
		return details, nil
	}
	for _, handle := range resource.HandleValues(record, "citation_list") {
		citation, err := lookup.ByHandle(ctx, resource.Citations, handle)
		if err != nil {
			return nil, err
		}
		summary := resource.Citations.Summary().Of(citation)
		if sourceHandle := citation.Str("source_handle"); sourceHandle != "" && lookup.includesSources() {
			source, err := lookup.ByHandle(ctx, resource.Sources, sourceHandle)
			if err != nil {
				return nil, err
			}
			locator, err := SourceDetails(ctx, lookup, source)
			if err != nil {
				return nil, err
			}
			summary["source"] = locator
		}
		details = append(details, summary)
	}
	return details, nil
}

func noteDetails(ctx context.Context, lookup *Reader, record resource.Object) ([]resource.NoteExcerpt, error) {
	details := []resource.NoteExcerpt{}
	if !lookup.view.Has("notes") {
		return details, nil
	}
	for _, handle := range resource.HandleValues(record, "note_list") {
		note, err := lookup.ByHandle(ctx, resource.Notes, handle)
		if err != nil {
			return nil, err
		}
		details = append(details, resource.ExcerptOf(note))
	}
	return details, nil
}

// Annotations are the evidence and notes read for a linked record or reference. Each is absent when its section was not read and an empty list when there is none.
type Annotations struct {
	Evidence []resource.Object      `json:"evidence,omitzero"`
	Notes    []resource.NoteExcerpt `json:"notes,omitzero"`
}

// nestedSections reads a linked record's or reference's evidence and notes.
// Evidence appears when requested and --evidence is not none; notes appear
// when the notes section is selected. Unselected data stays absent rather
// than appearing as an empty list.
func (l *Reader) nestedSections(ctx context.Context, source resource.Object, evidence bool) (Annotations, error) {
	var annotations Annotations
	var err error
	if evidence && l.evidenceLevel() != "none" {
		if annotations.Evidence, err = evidenceDetails(ctx, l, source); err != nil {
			return Annotations{}, err
		}
	}
	if l.view.Has("notes") {
		if annotations.Notes, err = noteDetails(ctx, l, source); err != nil {
			return Annotations{}, err
		}
	}
	return annotations, nil
}

// NameView is one of a person's names with its evidence and notes.
type NameView struct {
	Name string `json:"name"`
	Type any    `json:"type"`
	Annotations
}

func nameDetails(ctx context.Context, lookup *Reader, name resource.Object) (NameView, error) {
	annotations, err := lookup.nestedSections(ctx, name, true)
	return NameView{Name: resource.NameText(name), Type: name["type"], Annotations: annotations}, err
}

// LinkedEvent is a linked event's summary, carrying date_native with --native-dates and its place's summary, followed by its evidence and notes.
type LinkedEvent struct {
	Summary resource.Object `json:",embed"`
	Annotations
}

// eventDetails summarizes a linked event. Its own evidence appears only when
// evidence is requested; date_native only with --native-dates.
func eventDetails(ctx context.Context, lookup *Reader, event resource.Object, evidence bool) (*LinkedEvent, error) {
	summary := resource.Events.Summary().Of(event)
	if date := event.Obj("date"); date != nil && lookup.view.NativeDates {
		summary["date_native"] = date
	}
	if placeHandle := event.Str("place"); placeHandle != "" {
		place, err := lookup.ByHandle(ctx, resource.Places, placeHandle)
		if err != nil {
			return nil, err
		}
		summary["place"] = PlaceLabel{Handle: place["handle"], GrampsID: place["gramps_id"], Name: resource.PlaceName(place)}
	}
	annotations, err := lookup.nestedSections(ctx, event, evidence)
	if err != nil {
		return nil, err
	}
	return &LinkedEvent{Summary: summary, Annotations: annotations}, nil
}

// PlaceLabel names a linked event's place.
type PlaceLabel struct {
	Handle   any    `json:"handle"`
	GrampsID any    `json:"gramps_id"`
	Name     string `json:"name"`
}

// LinkedReference is a native child or event reference with the person or event it names, the event's primary role, and the reference's own evidence and notes.
type LinkedReference struct {
	Person    resource.Object `json:"person,omitzero"`
	Event     *LinkedEvent    `json:"event,omitempty"`
	Reference resource.Object `json:"reference"`
	Primary   string          `json:"primary,omitempty"`
	Annotations
}

// PersonView is a person's research view: the person's summary and the sections the view read.
type PersonView struct {
	Summary resource.Object `json:",embed"`
	*PersonNames
	ExternalIDs []PersonExternalID                      `json:"external_ids,omitzero"`
	Events      *resource.Listing[LinkedReference]      `json:"events,omitempty"`
	Families    *resource.Listing[PersonFamily]         `json:"families,omitempty"`
	Evidence    *resource.Listing[resource.Object]      `json:"evidence,omitempty"`
	Notes       *resource.Listing[resource.NoteExcerpt] `json:"notes,omitempty"`
}

// PersonExternalID is the type and stored value of an external ID attribute.
type PersonExternalID struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

func personExternalIDs(person resource.Object) []PersonExternalID {
	ids := []PersonExternalID{}
	for _, attr := range resource.List(person["attribute_list"]) {
		if resource.ExternalIdentityProvider(attr) != "" {
			ids = append(ids, PersonExternalID{Type: resource.AttributeType(attr), Value: attr.Str("value")})
		}
	}
	return ids
}

// PersonNames is the names section of a person view.
type PersonNames struct {
	PrimaryName    NameView   `json:"primary_name"`
	AlternateNames []NameView `json:"alternate_names"`
}

func PersonDetails(ctx context.Context, lookup *Reader, person resource.Object) (PersonView, error) {
	if err := Validate(resource.People, lookup.view); err != nil {
		return PersonView{}, err
	}
	person, err := lookup.personView(person)
	if err != nil {
		return PersonView{}, err
	}
	familyHandles := []string{}
	if lookup.view.Has("families") {
		familyHandles = append(resource.HandleValues(person, "family_list"), resource.HandleValues(person, "parent_family_list")...)
	}
	families, err := lookup.CopyRecords(ctx, resource.Families, familyHandles)
	if err != nil {
		return PersonView{}, err
	}
	if !lookup.view.Has("events") {
		for _, family := range families {
			delete(family, "event_ref_list")
		}
	}
	names, err := personNames(ctx, lookup, person)
	if err != nil {
		return PersonView{}, err
	}
	ownEvents, err := eventReferenceDetails(ctx, lookup, person)
	if err != nil {
		return PersonView{}, err
	}
	familyDetails, err := personFamilyDetails(ctx, lookup, person, families)
	if err != nil {
		return PersonView{}, err
	}
	evidence, err := evidenceDetails(ctx, lookup, person)
	if err != nil {
		return PersonView{}, err
	}
	notes, err := noteDetails(ctx, lookup, person)
	if err != nil {
		return PersonView{}, err
	}
	view := PersonView{Summary: resource.PersonSummary(person)}
	if lookup.view.Has("names") {
		view.PersonNames = &names
	}
	if lookup.view.Has("external-ids") {
		view.ExternalIDs = personExternalIDs(person)
	}
	if lookup.view.Has("events") {
		view.Events = boundedSection(ownEvents, len(ownEvents))
	}
	if lookup.view.Has("families") {
		view.Families = boundedSection(familyDetails, len(familyDetails))
	}
	if lookup.view.Has("evidence") && lookup.evidenceLevel() != "none" {
		view.Evidence = boundedSection(evidence, len(evidence))
	}
	if lookup.view.Has("notes") {
		view.Notes = boundedSection(notes, len(notes))
	}
	return view, nil
}

func personNames(ctx context.Context, lookup *Reader, person resource.Object) (PersonNames, error) {
	primary, err := nameDetails(ctx, lookup, person.Obj("primary_name"))
	if err != nil {
		return PersonNames{}, err
	}
	names := PersonNames{PrimaryName: primary, AlternateNames: []NameView{}}
	for _, name := range resource.List(person["alternate_names"]) {
		value, err := nameDetails(ctx, lookup, name)
		if err != nil {
			return PersonNames{}, err
		}
		names.AlternateNames = append(names.AlternateNames, value)
	}
	return names, nil
}

func (l *Reader) personView(person resource.Object) (resource.Object, error) {
	person, err := l.viewRecord(person)
	if err != nil {
		return nil, err
	}
	if !l.view.Has("evidence") {
		delete(person, "citation_list")
	}
	if !l.view.Has("names") {
		name := person.Obj("primary_name")
		if name != nil {
			delete(name, "citation_list")
			delete(name, "note_list")
		}
		delete(person, "alternate_names")
	}
	if !l.view.Has("events") {
		delete(person, "event_ref_list")
	}
	return person, nil
}

// eventReferenceDetails pairs each referenced event with its native reference.
// Reference evidence and notes describe the participation, not the event.
func eventReferenceDetails(ctx context.Context, lookup *Reader, record resource.Object) ([]LinkedReference, error) {
	out := []LinkedReference{}
	for i, ref := range resource.List(record["event_ref_list"]) {
		event, err := lookup.ByHandle(ctx, resource.Events, ref.Str("ref"))
		if err != nil {
			return nil, err
		}
		summary, err := eventDetails(ctx, lookup, event, true)
		if err != nil {
			return nil, err
		}
		annotations, err := lookup.nestedSections(ctx, ref, true)
		if err != nil {
			return nil, err
		}
		out = append(out, LinkedReference{Event: summary, Reference: ref, Primary: resource.PrimaryEventAt(record, i), Annotations: annotations})
	}
	return out, nil
}

// PersonFamily is a family a person view lists: the family's identity, parent handles, relationship and marriage, the name of a parent it has no handle for, whether the person is its child, its parents and children, its events with the events section, and its evidence and notes.
type PersonFamily struct {
	Summary      resource.Object   `json:",embed"`
	ParentFamily bool              `json:"parent_family"`
	Father       resource.Object   `json:"father,omitzero"`
	Mother       resource.Object   `json:"mother,omitzero"`
	Children     []LinkedReference `json:"children"`
	Events       []LinkedReference `json:"events,omitzero"`
	Annotations
}

func personFamilyDetails(ctx context.Context, lookup *Reader, person resource.Object, families []resource.Object) ([]PersonFamily, error) {
	familyDetails := []PersonFamily{}
	for _, family := range families {
		// The entry's children, and each parent it has a handle for, replace
		// the summary's names.
		keys := []string{"handle", "gramps_id", "father_handle", "mother_handle", "relationship", "marriage"}
		for _, role := range []string{"father", "mother"} {
			if family.Str(role+"_handle") == "" {
				keys = append(keys, role)
			}
		}
		summary, err := resource.Project(resource.Families.Summary().Of(family), keys)
		if err != nil {
			return nil, err
		}
		entry := PersonFamily{Summary: summary, Children: []LinkedReference{}}
		entry.ParentFamily = slices.Contains(resource.HandleValues(person, "parent_family_list"), family.Str("handle"))
		for _, role := range []struct {
			name   string
			parent *resource.Object
		}{{"father", &entry.Father}, {"mother", &entry.Mother}} {
			if handle := family.Str(role.name + "_handle"); handle != "" {
				member, err := lookup.ByHandle(ctx, resource.People, handle)
				if err != nil {
					return nil, err
				}
				*role.parent = resource.PersonSummary(member)
			}
		}
		for _, ref := range resource.List(family["child_ref_list"]) {
			child, err := lookup.ByHandle(ctx, resource.People, ref.Str("ref"))
			if err != nil {
				return nil, err
			}
			annotations, err := lookup.nestedSections(ctx, ref, true)
			if err != nil {
				return nil, err
			}
			entry.Children = append(entry.Children, LinkedReference{Person: resource.PersonSummary(child), Reference: ref, Annotations: annotations})
		}
		if lookup.view.Has("events") {
			ev, err := eventReferenceDetails(ctx, lookup, family)
			if err != nil {
				return nil, err
			}
			entry.Events = ev
		}
		annotations, err := lookup.nestedSections(ctx, family, true)
		if err != nil {
			return nil, err
		}
		entry.Annotations = annotations
		familyDetails = append(familyDetails, entry)
	}
	return familyDetails, nil
}
