package research

import (
	"context"
	"slices"

	"github.com/Loufe/grmps/internal/resource"
)

// WarmSelection fetches selected linked records across all roots before
// rendering any individual view. Roots come from this invocation's lookup.
// Bounds are applied per root, preserving native reference order and metadata.
func (l *Reader) WarmSelection(ctx context.Context, kind resource.Type, roots []resource.Object) error {
	unique := []resource.Object{}
	seen := map[string]bool{}
	for _, root := range roots {
		if !seen[root.Str("handle")] {
			unique = append(unique, root)
			seen[root.Str("handle")] = true
		}
	}
	if kind == resource.Sources {
		handles := []string{}
		if l.evidenceLevel() == "repositories" {
			for _, root := range unique {
				handles = append(handles, resource.ReferenceHandles(root, "reporef_list")...)
			}
		}
		return l.Batch(ctx, resource.Repositories, handles)
	}
	if kind != resource.People && !HasView(kind) {
		return nil
	}
	if err := Validate(kind, l.view); err != nil {
		return err
	}
	if kind == resource.People {
		return l.warmPeopleSelection(ctx, unique)
	}
	return l.warmExpandedSelection(ctx, kind, unique)
}

// warmResearchIncoming reads the authoritative backlinks of uncached refs in
// bounded type batches, retaining their records like Batch.
func (l *Reader) warmResearchIncoming(ctx context.Context, refs []resource.Reference) error {
	if l.links == nil {
		l.links = map[string][]resource.Reference{}
	}
	return l.ReadIncoming(ctx, refs, l.links)
}

func (l *Reader) researchIncoming(ctx context.Context, kind resource.Type, handle string) ([]resource.Reference, error) {
	key := kind.Name + "/" + handle
	if refs, exists := l.links[key]; exists {
		return slices.Clone(refs), nil
	}
	refs, err := l.Incoming(ctx, kind, handle)
	if err != nil {
		return nil, err
	}
	if l.links == nil {
		l.links = map[string][]resource.Reference{}
	}
	l.links[key] = refs
	return slices.Clone(refs), nil
}

func (l *Reader) warmPeopleSelection(ctx context.Context, roots []resource.Object) error {
	records := []resource.Object{}
	families, people, events := []string{}, []string{}, []string{}
	for _, root := range roots {
		person, err := l.personView(root)
		if err != nil {
			return err
		}
		records = append(records, person, person.Obj("primary_name"))
		records = append(records, resource.List(person["alternate_names"])...)
		records = append(records, resource.List(person["event_ref_list"])...)
		events = append(events, resource.ReferenceHandles(person, "event_ref_list")...)
		if l.view.Has("families") {
			families = append(families, resource.HandleValues(person, "family_list")...)
			families = append(families, resource.HandleValues(person, "parent_family_list")...)
		}
	}
	linked, err := l.CopyRecords(ctx, resource.Families, families)
	if err != nil {
		return err
	}
	for _, family := range linked {
		if !l.view.Has("events") {
			delete(family, "event_ref_list")
		}
		people = append(people, family.Str("father_handle"), family.Str("mother_handle"))
		people = append(people, resource.ReferenceHandles(family, "child_ref_list")...)
		events = append(events, resource.ReferenceHandles(family, "event_ref_list")...)
		records = append(records, family)
		records = append(records, resource.List(family["child_ref_list"])...)
		records = append(records, resource.List(family["event_ref_list"])...)
	}
	if err := l.Batch(ctx, resource.People, people); err != nil {
		return err
	}
	linked, err = l.CopyRecords(ctx, resource.Events, events)
	if err != nil {
		return err
	}
	places := []string{}
	for _, event := range linked {
		places = append(places, event.Str("place"))
	}
	if err := l.Batch(ctx, resource.Places, places); err != nil {
		return err
	}
	return warmEvidence(ctx, l, append(records, linked...))
}

// expandedSelection accumulates the records and handles an expanded research
// view renders, so their native reads can be batched.
type expandedSelection struct {
	records                                           []resource.Object
	people, events, places, media, sources, hierarchy []string
	incoming                                          []resource.Reference
	incomingByRoot                                    map[string][]resource.Reference
}

func (l *Reader) warmExpandedSelection(ctx context.Context, kind resource.Type, roots []resource.Object) error {
	selection := &expandedSelection{incomingByRoot: map[string][]resource.Reference{}}
	if err := l.warmIncoming(ctx, kind, roots); err != nil {
		return err
	}
	for _, original := range roots {
		if err := l.collectExpandedRoot(ctx, selection, kind, original); err != nil {
			return err
		}
	}
	if err := l.BatchReferences(ctx, selection.incoming); err != nil {
		return err
	}
	if err := l.collectIncomingEvidence(ctx, selection, kind, roots); err != nil {
		return err
	}
	return l.warmExpandedRecords(ctx, selection)
}

// warmIncoming reads every root's referrers in one batch when the view
// renders owners or participants.
func (l *Reader) warmIncoming(ctx context.Context, kind resource.Type, roots []resource.Object) error {
	if !l.readsOwners(kind) && !l.readsParticipants(kind) {
		return nil
	}
	refs := []resource.Reference{}
	for _, root := range roots {
		refs = append(refs, resource.Reference{Type: kind, Handle: root.Str("handle")})
	}
	return l.warmResearchIncoming(ctx, refs)
}

func (l *Reader) collectExpandedRoot(ctx context.Context, selection *expandedSelection, kind resource.Type, root resource.Object) error {
	if kind == resource.Families {
		var err error
		if root, err = l.collectFamilyMembers(selection, root); err != nil {
			return err
		}
	}
	selection.records = append(selection.records, root)
	if l.view.Has("attributes") {
		selection.records = append(selection.records, resource.List(root["attribute_list"])...)
	}
	if l.view.Has("media") {
		if err := l.collectMediaReferences(selection, root); err != nil {
			return err
		}
	}
	if place := l.hierarchyRoot(kind, root); place != "" {
		selection.hierarchy = append(selection.hierarchy, place)
	}
	if kind == resource.Citations && l.expandsCitationSource() {
		selection.sources = append(selection.sources, root.Str("source_handle"))
	}
	if l.readsOwners(kind) {
		if err := l.collectIncoming(ctx, selection, kind, root, false); err != nil {
			return err
		}
	}
	if l.readsParticipants(kind) {
		return l.collectIncoming(ctx, selection, kind, root, true)
	}
	return nil
}

func (l *Reader) collectIncoming(ctx context.Context, selection *expandedSelection, kind resource.Type, root resource.Object, onlyParticipants bool) error {
	refs, _, err := l.selectedResearchReferences(ctx, kind, root, onlyParticipants)
	if err != nil {
		return err
	}
	selection.incoming = append(selection.incoming, refs...)
	selection.incomingByRoot[root.Str("handle")] = append(selection.incomingByRoot[root.Str("handle")], refs...)
	return nil
}

// collectFamilyMembers returns the family's rendered view and collects its
// parents, children and events.
func (l *Reader) collectFamilyMembers(selection *expandedSelection, family resource.Object) (resource.Object, error) {
	root, _, err := l.familyView(family)
	if err != nil {
		return nil, err
	}
	if l.view.Has("parents") {
		parents, _, err := l.familyParents(root)
		if err != nil {
			return nil, err
		}
		for _, parent := range parents {
			selection.people = append(selection.people, parent.Str("handle"))
		}
	}
	selection.people = append(selection.people, resource.ReferenceHandles(root, "child_ref_list")...)
	selection.events = append(selection.events, resource.ReferenceHandles(root, "event_ref_list")...)
	selection.records = append(selection.records, resource.List(root["child_ref_list"])...)
	selection.records = append(selection.records, resource.List(root["event_ref_list"])...)
	return root, nil
}

func (l *Reader) collectMediaReferences(selection *expandedSelection, root resource.Object) error {
	refs, _, err := root.ObjectsField("media_list")
	if err != nil {
		return err
	}
	for _, ref := range bounded(refs, l.view.LinkedLimit) {
		selection.media = append(selection.media, ref.Str("ref"))
		selection.records = append(selection.records, ref)
		if l.view.Has("attributes") {
			selection.records = append(selection.records, resource.List(ref["attribute_list"])...)
		}
	}
	return nil
}

// collectIncomingEvidence collects evidence on the exact native reference
// containers used by the renderer, including attributes, event roles and
// media crops.
func (l *Reader) collectIncomingEvidence(ctx context.Context, selection *expandedSelection, kind resource.Type, roots []resource.Object) error {
	for _, root := range roots {
		for _, ref := range selection.incomingByRoot[root.Str("handle")] {
			owner, err := l.BorrowByHandle(ctx, ref.Type, ref.Handle)
			if err != nil {
				return err
			}
			if err := l.collectReferenceContainers(selection, owner, kind, root.Str("handle")); err != nil {
				return err
			}
			if ref.Type == resource.Families {
				selection.people = append(selection.people, owner.Str("father_handle"), owner.Str("mother_handle"))
			}
			if ref.Type == resource.Citations && l.expandsCitationSource() {
				selection.sources = append(selection.sources, owner.Str("source_handle"))
			}
		}
	}
	return nil
}

func (l *Reader) collectReferenceContainers(selection *expandedSelection, owner resource.Object, kind resource.Type, handle string) error {
	for _, location := range resource.ReferenceLocations(owner, kind, handle) {
		container, err := referenceContainer(owner, location)
		if err != nil {
			return err
		}
		if object, ok := container.(map[string]any); ok {
			metadata := resource.Object(object)
			selection.records = append(selection.records, metadata)
			if l.view.Has("attributes") {
				selection.records = append(selection.records, resource.List(metadata["attribute_list"])...)
			}
		}
	}
	return nil
}

// warmExpandedRecords batches the collected people, events, places, media,
// evidence and place hierarchies.
func (l *Reader) warmExpandedRecords(ctx context.Context, selection *expandedSelection) error {
	if err := l.Batch(ctx, resource.People, selection.people); err != nil {
		return err
	}
	linkedEvents, err := l.BorrowRecords(ctx, resource.Events, selection.events)
	if err != nil {
		return err
	}
	records, places := selection.records, selection.places
	for _, event := range linkedEvents {
		places = append(places, event.Str("place"))
		records = append(records, event)
	}
	if err := l.Batch(ctx, resource.Places, append(places, selection.hierarchy...)); err != nil {
		return err
	}
	if err := l.Batch(ctx, resource.Media, selection.media); err != nil {
		return err
	}
	if err := warmEvidenceWithSources(ctx, l, records, selection.sources, l.researchCitations()); err != nil {
		return err
	}
	_, err = l.walkPlaceHierarchies(ctx, selection.hierarchy, l.BorrowByHandle)
	return err
}
