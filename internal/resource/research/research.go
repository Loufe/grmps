// Package research renders read-only research views over a [resource.Lookup]:
// person, family, event, place, citation, media and source details with
// selectable sections and evidence levels, place hierarchies, and person and
// place timelines. A [Reader] carries the view options and its warmed caches.
package research

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

// HasView reports whether kind has an expanded research view; people have
// their own person view.
func HasView(kind resource.Type) bool {
	_, ok := researchSections[kind]
	return ok && kind != resource.People
}

var researchSections = map[resource.Type][]string{
	resource.People:    {"names", "external-ids", "events", "families", "evidence", "notes"},
	resource.Families:  {"parents", "children", "events", "evidence", "notes", "media", "attributes"},
	resource.Events:    {"provenance", "evidence", "notes", "media", "attributes", "references", "participants", "hierarchy"},
	resource.Places:    {"provenance", "evidence", "notes", "media", "attributes", "references", "hierarchy"},
	resource.Citations: {"provenance", "evidence", "notes", "media", "attributes", "references"},
	resource.Media:     {"provenance", "evidence", "notes", "media", "attributes", "references"},
}

// Sections owns its result and lists only sections supported by a kind.
func Sections(kind resource.Type) []string {
	return slices.Clone(researchSections[kind])
}

func knownResearchSection(section string) bool {
	for _, sections := range researchSections {
		if slices.Contains(sections, section) {
			return true
		}
	}
	return false
}

func Validate(kind resource.Type, options Options) error {
	if err := options.Validate(); err != nil {
		return fault.InvalidInput(err)
	}
	sections := Sections(kind)
	for _, section := range options.Sections {
		if !slices.Contains(sections, section) {
			return fault.InvalidInput(fmt.Errorf("%s research views have no %s section", kind.Singular, section))
		}
	}
	return nil
}

func researchSummary(kind resource.Type, record resource.Object) resource.Object {
	var value resource.Object
	if kind == resource.People {
		value = resource.PersonSummary(record)
	} else {
		value = kind.Summary().Of(record)
	}
	value["private"] = record["private"]
	switch kind {
	case resource.Places:
		value["name"], value["type"], value["latitude"], value["longitude"] = resource.PlaceName(record), record["place_type"], record["lat"], record["long"]
		value["alternate_names"] = record["alt_names"]
		value["local_name"] = record["name"]
		value["alternate_locations"] = record["alt_loc"]
		value["urls"] = record["urls"]
	case resource.Media:
		value["checksum"] = record["checksum"]
	}
	return value
}

// boundedSection lists the records a section read out of total.
func boundedSection[T any](records []T, total int) *resource.Listing[T] {
	listing := resource.ListingOf(records, &total, len(records) == total)
	return &listing
}

func (l *Reader) researchEvidence(ctx context.Context, records []resource.Object) error {
	return warmEvidenceWithSources(ctx, l, records, nil, l.researchCitations())
}

// bounded returns at most limit leading items; limit 0 keeps them all.
func bounded[T any](items []T, limit int) []T {
	if limit > 0 && len(items) > limit {
		return items[:limit]
	}
	return items
}

// readsOwners reports whether the view renders the records referencing kind.
func (l *Reader) readsOwners(kind resource.Type) bool {
	return kind != resource.Families && (l.view.Has("references") || kind == resource.Media && l.view.Has("provenance"))
}

// readsParticipants reports whether the view renders an event's people and
// families.
func (l *Reader) readsParticipants(kind resource.Type) bool {
	return kind == resource.Events && l.view.Has("participants")
}

// participates reports whether a referrer belongs in the view's participants,
// which then leave the other referrers.
func (l *Reader) participates(kind resource.Type, ref resource.Reference) bool {
	return l.readsParticipants(kind) && (ref.Type == resource.People || ref.Type == resource.Families)
}

// expandsCitationSource reports whether citation provenance includes the
// citation's source.
func (l *Reader) expandsCitationSource() bool {
	return l.view.Has("provenance") && l.includesSources()
}

// hierarchyRoot returns the place whose hierarchy a place or event view
// renders, or "" when there is none.
func (l *Reader) hierarchyRoot(kind resource.Type, record resource.Object) string {
	if !l.view.Has("hierarchy") {
		return ""
	}
	switch kind {
	case resource.Places:
		return record.Str("handle")
	case resource.Events:
		return record.Str("place")
	}
	return ""
}

// researchCitations reports whether research views read record citations.
func (l *Reader) researchCitations() bool {
	return l.view.Has("evidence") || l.view.Has("provenance")
}

// AttributeView is a native attribute followed by its evidence and notes.
type AttributeView struct {
	Attribute resource.Object `json:"attribute"`
	Annotations
}

func (l *Reader) researchAttributes(ctx context.Context, record resource.Object) ([]AttributeView, error) {
	attrs, _, err := record.ObjectsField("attribute_list")
	if err != nil {
		return nil, err
	}
	if err := l.researchEvidence(ctx, attrs); err != nil {
		return nil, err
	}
	values := []AttributeView{}
	for _, attr := range attrs {
		value, err := resource.Clone(attr)
		if err != nil {
			return nil, err
		}
		annotations, err := l.annotate(ctx, attr)
		if err != nil {
			return nil, err
		}
		values = append(values, AttributeView{Attribute: value, Annotations: annotations})
	}
	return values, nil
}

// MediaLink is a media reference with the media's summary, the reference's attributes with the attributes section, and its evidence and notes.
type MediaLink struct {
	Reference  resource.Object `json:"reference"`
	Media      resource.Object `json:"media"`
	Attributes []AttributeView `json:"attributes,omitzero"`
	Annotations
}

func (l *Reader) outgoingMedia(ctx context.Context, record resource.Object) (*resource.Listing[MediaLink], error) {
	refs, _, err := record.ObjectsField("media_list")
	if err != nil {
		return nil, err
	}
	total := len(refs)
	refs = bounded(refs, l.view.LinkedLimit)
	handles := []string{}
	for _, ref := range refs {
		handles = append(handles, ref.Str("ref"))
	}
	if err := l.Batch(ctx, resource.Media, handles); err != nil {
		return nil, err
	}
	if err := l.researchEvidence(ctx, refs); err != nil {
		return nil, err
	}
	values := []MediaLink{}
	for _, ref := range refs {
		media, err := l.ByHandle(ctx, resource.Media, ref.Str("ref"))
		if err != nil {
			return nil, err
		}
		value := MediaLink{Reference: ref, Media: researchSummary(resource.Media, media)}
		if l.view.Has("attributes") {
			if value.Attributes, err = l.researchAttributes(ctx, ref); err != nil {
				return nil, err
			}
		}
		if value.Annotations, err = l.annotate(ctx, ref); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return boundedSection(values, total), nil
}

// referenceContainer returns the complete native object containing a reference,
// retaining name/event/crop evidence instead of displaying only the linked ID.
func referenceContainer(record resource.Object, path string) (any, error) {
	parts := strings.Split(path, ".")
	parts = parts[:len(parts)-1]
	var value any = map[string]any(record)
	for _, token := range parts {
		key, indexText, hasIndex := strings.Cut(token, "[")
		object, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid native reference path %s", path)
		}
		value = object[key]
		if hasIndex {
			index, err := strconv.Atoi(strings.TrimSuffix(indexText, "]"))
			items, ok := value.([]any)
			if err != nil || !ok || index < 0 || index >= len(items) {
				return nil, fmt.Errorf("invalid native reference path %s", path)
			}
			value = items[index]
		}
	}
	return value, nil
}

// selectedResearchReferences selects the record's participants or its other
// referrers, so no referrer is listed in both.
func (l *Reader) selectedResearchReferences(ctx context.Context, kind resource.Type, record resource.Object, participants bool) ([]resource.Reference, int, error) {
	refs, err := l.researchIncoming(ctx, kind, record.Str("handle"))
	if err != nil {
		return nil, 0, err
	}
	selected := []resource.Reference{}
	for _, ref := range refs {
		if l.participates(kind, ref) == participants {
			selected = append(selected, ref)
		}
	}
	return bounded(selected, l.view.LinkedLimit), len(selected), nil
}

// Referrer is a record that references the viewed record: its type and summary, each place it holds the reference, and for a citation its source or for a family its parents.
type Referrer struct {
	Type       string            `json:"type"`
	Owner      resource.Object   `json:"owner"`
	References []ReferenceLink   `json:"references"`
	Source     *SourceView       `json:"source,omitempty"`
	Parents    []resource.Object `json:"parents,omitzero"`
	title      string
}

// ReferenceLink is one native reference to the viewed record: its path in the owner, the native object holding it, and that object's attributes, evidence and notes.
type ReferenceLink struct {
	Path       string          `json:"path"`
	Metadata   any             `json:"metadata"`
	Attributes []AttributeView `json:"attributes,omitzero"`
	Annotations
}

func (l *Reader) incomingResearch(ctx context.Context, kind resource.Type, record resource.Object, participants bool) (*resource.Listing[Referrer], error) {
	selected, total, err := l.selectedResearchReferences(ctx, kind, record, participants)
	if err != nil {
		return nil, err
	}
	if err := l.BatchReferences(ctx, selected); err != nil {
		return nil, err
	}
	values := []Referrer{}
	for _, ref := range selected {
		owner, err := l.ByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return nil, err
		}
		links, err := l.referenceLinks(ctx, kind, record.Str("handle"), ref, owner)
		if err != nil {
			return nil, err
		}
		value := Referrer{Type: ref.Type.Singular, Owner: researchSummary(ref.Type, owner), References: links, title: ref.Type.Title(owner)}
		if ref.Type == resource.Citations && l.expandsCitationSource() && owner.Str("source_handle") != "" {
			source, err := l.ByHandle(ctx, resource.Sources, owner.Str("source_handle"))
			if err != nil {
				return nil, err
			}
			if value.Source, err = SourceDetails(ctx, l, source); err != nil {
				return nil, err
			}
		}
		if ref.Type == resource.Families {
			handles := []string{owner.Str("father_handle"), owner.Str("mother_handle")}
			parents, err := l.CopyRecords(ctx, resource.People, handles)
			if err != nil {
				return nil, err
			}
			value.Parents = []resource.Object{}
			for _, person := range parents {
				value.Parents = append(value.Parents, resource.PersonSummary(person))
			}
		}
		values = append(values, value)
	}
	return boundedSection(values, total), nil
}

// referenceLinks renders each place owner references the viewed record.
func (l *Reader) referenceLinks(ctx context.Context, kind resource.Type, handle string, ref resource.Reference, owner resource.Object) ([]ReferenceLink, error) {
	locations := resource.ReferenceLocations(owner, kind, handle)
	if len(locations) == 0 {
		return nil, fault.Conflict(fmt.Errorf("%s %s stopped referencing this %s; repeat inspection", ref.Type.Singular, ref.Handle, kind.Singular))
	}
	links := []ReferenceLink{}
	for _, location := range locations {
		container, err := referenceContainer(owner, location)
		if err != nil {
			return nil, err
		}
		link := ReferenceLink{Path: location, Metadata: container}
		if object, ok := container.(map[string]any); ok {
			metadata := resource.Object(object)
			if l.view.Has("attributes") {
				if link.Attributes, err = l.researchAttributes(ctx, metadata); err != nil {
					return nil, err
				}
			}
			if err := l.researchEvidence(ctx, []resource.Object{metadata}); err != nil {
				return nil, err
			}
			if link.Annotations, err = l.annotate(ctx, metadata); err != nil {
				return nil, err
			}
		}
		links = append(links, link)
	}
	return links, nil
}

// RecordView is a family, event, place, citation or media research view: the sections the view read and how complete each is, followed by the record's summary, which keeps record fields such as date_native, an event's place, a citation's source and a media original. A family's summary keeps only its identity, parent handles, relationship and privacy; its sections replace the rest.
type RecordView struct {
	kind             resource.Type
	title            string
	Summary          resource.Object                         `json:",embed"`
	Attributes       *resource.Listing[AttributeView]        `json:"attributes,omitempty"`
	Evidence         *resource.Listing[resource.Object]      `json:"evidence,omitempty"`
	Notes            *resource.Listing[resource.NoteExcerpt] `json:"notes,omitempty"`
	Media            *resource.Listing[MediaLink]            `json:"media,omitempty"`
	Provenance       []resource.Object                       `json:"provenance,omitzero"`
	Participants     *resource.Listing[Referrer]             `json:"participants,omitempty"`
	Hierarchy        *Hierarchy                              `json:"hierarchy,omitempty"`
	ReferencedBy     *resource.Listing[Referrer]             `json:"referenced_by,omitempty"`
	Owners           *resource.Listing[Referrer]             `json:"owners,omitempty"`
	Parents          *resource.Listing[FamilyParent]         `json:"parents,omitempty"`
	Children         *resource.Listing[LinkedReference]      `json:"children,omitempty"`
	Events           *resource.Listing[LinkedReference]      `json:"events,omitempty"`
	SectionStatus    map[string]resource.SectionCount        `json:"section_status"`
	SectionsComplete bool                                    `json:"sections_complete"`
}

func Details(ctx context.Context, lookup *Reader, kind resource.Type, record resource.Object) (RecordView, error) {
	if !HasView(kind) {
		return RecordView{}, fmt.Errorf("no expanded research view for %s", kind.Name)
	}
	if err := Validate(kind, lookup.view); err != nil {
		return RecordView{}, err
	}
	view := RecordView{kind: kind, title: kind.Title(record)}
	// Top-level attributes, evidence and notes count against the native
	// lists; a family's were bounded before reading, so it keeps their totals.
	totals := map[string]int{"attributes": len(resource.List(record["attribute_list"])), "evidence": len(resource.HandleValues(record, "citation_list")), "notes": len(resource.HandleValues(record, "note_list"))}
	if kind == resource.Families {
		var err error
		if record, totals, err = lookup.familyView(record); err != nil {
			return RecordView{}, err
		}
		if err := lookup.familySections(ctx, record, totals, &view); err != nil {
			return RecordView{}, err
		}
	}
	view.Summary = researchSummary(kind, record)
	if kind == resource.Families {
		var err error
		if view.Summary, err = resource.Project(view.Summary, []string{"handle", "gramps_id", "father_handle", "mother_handle", "relationship", "private"}); err != nil {
			return RecordView{}, err
		}
	}
	if err := lookup.enrichResearchEvidence(ctx, kind, record, totals, &view); err != nil {
		return RecordView{}, err
	}
	if err := lookup.researchRecordSections(ctx, kind, record, &view); err != nil {
		return RecordView{}, err
	}
	if err := lookup.researchOwners(ctx, kind, record, &view); err != nil {
		return RecordView{}, err
	}
	if kind == resource.Families && view.Media != nil {
		total := totals["media"]
		view.Media.Total, view.Media.Complete = &total, view.Media.Count == total
	}
	view.completeSections()
	return view, nil
}

func (l *Reader) enrichResearchEvidence(ctx context.Context, kind resource.Type, record resource.Object, totals map[string]int, view *RecordView) error {
	if record.Obj("date") != nil && l.view.NativeDates {
		view.Summary["date_native"] = record["date"]
	}
	if l.view.Has("attributes") {
		attrs, err := l.researchAttributes(ctx, record)
		if err != nil {
			return err
		}
		view.Attributes = boundedSection(attrs, totals["attributes"])
	}
	if err := l.researchEvidence(ctx, []resource.Object{record}); err != nil {
		return err
	}
	annotations, err := l.annotate(ctx, record)
	if err != nil {
		return err
	}
	// A selected evidence section whose citations were not expanded
	// reports count 0 against the native total.
	if l.view.Has("evidence") {
		view.Evidence = boundedSection(annotations.Evidence, totals["evidence"])
	}
	if annotations.Notes != nil {
		view.Notes = boundedSection(annotations.Notes, totals["notes"])
	}
	if l.view.Has("media") {
		if view.Media, err = l.outgoingMedia(ctx, record); err != nil {
			return err
		}
	}
	if (kind == resource.Events || kind == resource.Places) && l.view.Has("provenance") && !l.view.Has("evidence") {
		if view.Provenance, err = evidenceDetails(ctx, l, record); err != nil {
			return err
		}
	}
	return nil
}

func (l *Reader) researchRecordSections(ctx context.Context, kind resource.Type, record resource.Object, view *RecordView) error {
	switch kind {
	case resource.Events:
		return l.eventResearchSections(ctx, kind, record, view)
	case resource.Places:
		return l.hierarchySection(ctx, kind, record, view)
	case resource.Citations:
		return l.citationResearchSections(ctx, record, view)
	case resource.Media:
		if l.view.Has("provenance") {
			view.Summary["original"] = OriginalFile{Checksum: record["checksum"], Path: record["path"], MIME: record["mime"], Date: record["date"], OriginalURLs: resource.OriginalURLs(record)}
		}
	}
	return nil
}

// OriginalFile is a media record's original file: its checksum, path, type, date and the URLs it was retrieved from.
type OriginalFile struct {
	Checksum     any      `json:"checksum"`
	Path         any      `json:"path"`
	MIME         any      `json:"mime"`
	Date         any      `json:"date"`
	OriginalURLs []string `json:"original_urls"`
}

func (l *Reader) eventResearchSections(ctx context.Context, kind resource.Type, record resource.Object, view *RecordView) error {
	if l.readsParticipants(kind) {
		participants, err := l.incomingResearch(ctx, kind, record, true)
		if err != nil {
			return err
		}
		view.Participants = participants
	}
	return l.hierarchySection(ctx, kind, record, view)
}

// hierarchySection renders a place's hierarchy, or an event's place and its
// hierarchy. An event's place summary replaces the event summary's place name.
func (l *Reader) hierarchySection(ctx context.Context, kind resource.Type, record resource.Object, view *RecordView) error {
	root := l.hierarchyRoot(kind, record)
	if root == "" {
		return nil
	}
	if kind == resource.Events {
		place, err := l.ByHandle(ctx, resource.Places, root)
		if err != nil {
			return err
		}
		view.Summary["place"] = researchSummary(resource.Places, place)
	}
	hierarchy, err := l.PlaceHierarchy(ctx, root)
	if err != nil {
		return err
	}
	view.Hierarchy = &hierarchy
	return nil
}

// citationResearchSections adds a citation's source handle and, when
// evidence expands sources, the source's details in place of its title.
func (l *Reader) citationResearchSections(ctx context.Context, record resource.Object, view *RecordView) error {
	if l.view.Has("provenance") {
		view.Summary["source_handle"] = record["source_handle"]
		if record.Str("source_handle") != "" && l.expandsCitationSource() {
			source, err := l.ByHandle(ctx, resource.Sources, record.Str("source_handle"))
			if err != nil {
				return err
			}
			if view.Summary["source"], err = SourceDetails(ctx, l, source); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *Reader) researchOwners(ctx context.Context, kind resource.Type, record resource.Object, view *RecordView) error {
	if l.readsOwners(kind) {
		owners, err := l.incomingResearch(ctx, kind, record, false)
		if err != nil {
			return err
		}
		if l.view.Has("references") {
			view.ReferencedBy = owners
		}
		if kind == resource.Media && l.view.Has("provenance") {
			view.Owners = owners
		}
	}
	return nil
}

// listingCount is how much of a listed section a view read, or nil when the
// section is absent.
func listingCount[T any](listing *resource.Listing[T]) *resource.SectionCount {
	if listing == nil {
		return nil
	}
	return &resource.SectionCount{Count: listing.Count, Total: listing.Total, Complete: listing.Complete}
}

// completeSections records how complete each section is.
func (v *RecordView) completeSections() {
	counts := map[string]*resource.SectionCount{
		"participants": listingCount(v.Participants), "referenced_by": listingCount(v.ReferencedBy), "owners": listingCount(v.Owners),
		"media": listingCount(v.Media), "parents": listingCount(v.Parents), "children": listingCount(v.Children), "events": listingCount(v.Events),
		"attributes": listingCount(v.Attributes), "evidence": listingCount(v.Evidence), "notes": listingCount(v.Notes),
	}
	if v.Hierarchy != nil {
		counts["hierarchy"] = &resource.SectionCount{Count: v.Hierarchy.Count, Complete: v.Hierarchy.Complete, Boundary: v.Hierarchy.Boundary}
	}
	v.SectionStatus, v.SectionsComplete = map[string]resource.SectionCount{}, true
	for section, count := range counts {
		if count != nil {
			v.SectionStatus[section] = *count
			v.SectionsComplete = v.SectionsComplete && count.Complete
		}
	}
}
