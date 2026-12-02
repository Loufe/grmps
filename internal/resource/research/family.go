package research

import (
	"context"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/resource"
)

// familyView owns and bounds the primary lists before any linked reads.
// Native reference metadata remains complete within each retained row.
func (l *Reader) familyView(family resource.Object) (resource.Object, map[string]int, error) {
	record, err := resource.Clone(family)
	if err != nil {
		return nil, nil, err
	}
	totals := map[string]int{}
	for _, list := range []struct{ field, section string }{
		{"child_ref_list", "children"}, {"event_ref_list", "events"}, {"media_list", "media"},
		{"attribute_list", "attributes"}, {"citation_list", "evidence"}, {"note_list", "notes"},
	} {
		if !l.view.Has(list.section) {
			delete(record, list.field)
			continue
		}
		values, found, err := record.ArrayField(list.field)
		if err != nil {
			return nil, nil, err
		}
		if !found {
			values = []any{}
		}
		if list.field == "citation_list" || list.field == "note_list" {
			handles, _, err := record.HandlesField(list.field)
			if err != nil {
				return nil, nil, fmt.Errorf("family %w", err)
			}
			// A repeated handle names one linked record.
			values = []any{}
			for _, handle := range handles {
				if !slices.Contains(values, any(handle)) {
					values = append(values, handle)
				}
			}
		} else if _, _, err := record.ObjectsField(list.field); err != nil {
			return nil, nil, err
		}
		totals[list.section] = len(values)
		if list.field == "citation_list" && l.evidenceLevel() == "none" {
			values = []any{}
		}
		record[list.field] = bounded(values, l.view.LinkedLimit)
	}
	return record, totals, nil
}

func (l *Reader) familyParents(family resource.Object) ([]resource.Object, int, error) {
	parents := []resource.Object{}
	for _, role := range []string{"father", "mother"} {
		field := role + "_handle"
		value, found := family[field]
		handle, ok := value.(string)
		if found && !ok {
			return nil, 0, fmt.Errorf("family %s must be a record handle", resource.Families.Kind().FieldLabel(field))
		}
		if found && handle != "" {
			parents = append(parents, resource.Object{"role": role, "handle": handle})
		}
	}
	return bounded(parents, l.view.LinkedLimit), len(parents), nil
}

// familyReference renders a child or event reference; its evidence follows
// the family evidence section so unread citations never appear as empty lists.
func (l *Reader) familyReference(ctx context.Context, ref resource.Object) (LinkedReference, error) {
	annotations, err := l.nestedSections(ctx, ref, l.view.Has("evidence"))
	return LinkedReference{Reference: ref, Annotations: annotations}, err
}

// FamilyParent is a family's father or mother.
type FamilyParent struct {
	Role   string          `json:"role"`
	Person resource.Object `json:"person"`
}

// familySections reads a family view's parents, children and events sections.
func (l *Reader) familySections(ctx context.Context, family resource.Object, totals map[string]int, view *RecordView) error {
	if l.view.Has("parents") {
		parents, parentTotal, err := l.familyParents(family)
		if err != nil {
			return err
		}
		values := []FamilyParent{}
		for _, parent := range parents {
			person, err := l.ByHandle(ctx, resource.People, parent.Str("handle"))
			if err != nil {
				return err
			}
			values = append(values, FamilyParent{Role: parent.Str("role"), Person: resource.PersonSummary(person)})
		}
		view.Parents = boundedSection(values, parentTotal)
	}
	if l.view.Has("children") {
		values := []LinkedReference{}
		for _, ref := range resource.List(family["child_ref_list"]) {
			person, err := l.ByHandle(ctx, resource.People, ref.Str("ref"))
			if err != nil {
				return err
			}
			value, err := l.familyReference(ctx, ref)
			if err != nil {
				return err
			}
			value.Person = resource.PersonSummary(person)
			values = append(values, value)
		}
		view.Children = boundedSection(values, totals["children"])
	}
	if l.view.Has("events") {
		values := []LinkedReference{}
		for _, ref := range resource.List(family["event_ref_list"]) {
			event, err := l.ByHandle(ctx, resource.Events, ref.Str("ref"))
			if err != nil {
				return err
			}
			value, err := l.familyReference(ctx, ref)
			if err != nil {
				return err
			}
			if value.Event, err = eventDetails(ctx, l, event, l.view.Has("evidence")); err != nil {
				return err
			}
			values = append(values, value)
		}
		view.Events = boundedSection(values, totals["events"])
	}
	return nil
}
