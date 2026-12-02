package write

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

func CheckPersonWrite(ctx context.Context, lookup *resource.Lookup, after resource.Object) error {
	changes, err := personPUTChangesVitals(ctx, lookup, after)
	if err != nil {
		return err
	}
	if changes {
		return fault.InvalidInput(fmt.Errorf("typed person update would recalculate selected or unset birth/death references; this API cannot preserve the reviewed selections; person update was not sent"))
	}
	return nil
}

// Typed person PUT recomputes vital indexes (pinned gramps-web-api
// api/resources/util.py:1869-1870; see the person-primary-events server gap).
// Refuse a write that cannot retain the reviewed choices, including an unset
// choice; never change evidence roles.
func personPUTChangesVitals(ctx context.Context, lookup *resource.Lookup, person resource.Object) (bool, error) {
	refs, _, err := person.ObjectsField("event_ref_list")
	if err != nil {
		return false, err
	}
	indices, err := NativePrimaryIndices(ctx, lookup, person)
	if err != nil {
		return false, err
	}
	required := false
	for _, primary := range []string{"birth", "death"} {
		field := primary + "_ref_index"
		if person[field] == nil {
			continue
		}
		index, err := strconv.Atoi(person.Str(field))
		if err != nil || index < -1 || index >= len(refs) {
			return false, fmt.Errorf("person has invalid %s", resource.People.Kind().FieldLabel(field))
		}
		required = required || index != indices[field]
	}
	return required, nil
}

// CheckUnsetPrimary refuses the implicit selection of Primary birth and death
// references by native person PUT when submitted indices are -1, rather than
// demoting evidence roles or choosing a competing claim on the user's behalf.
func CheckUnsetPrimary(ctx context.Context, lookup *resource.Lookup, person resource.Object) error {
	unset := []string{}
	for _, field := range resource.PrimaryEventFields {
		if _, exists := person[field]; !exists {
			continue
		}
		index, err := strconv.Atoi(person.Str(field))
		if err != nil || index < -1 {
			return fmt.Errorf("person %s has invalid %s", person.Str("handle"), resource.People.Kind().FieldLabel(field))
		}
		if index == -1 {
			unset = append(unset, field)
		}
	}
	if len(unset) == 0 {
		return nil
	}
	indices, err := NativePrimaryIndices(ctx, lookup, person)
	if err != nil {
		return fmt.Errorf("cannot check unset primary events for person %s: %w", person.Str("handle"), err)
	}
	for _, field := range unset {
		if indices[field] >= 0 {
			return fmt.Errorf("person %s has unset %s but a Primary %s reference; native PUT would select it implicitly; the typed API cannot preserve that unset choice; explicitly review the selection before editing", person.Str("handle"), resource.People.Kind().FieldLabel(field), field[:len(field)-len("_ref_index")])
		}
	}
	return nil
}

// CheckPersonWriteSteps checks the entire plan before its first write, including events not yet
// created on the server. Verify-only person steps never send a person PUT.
func CheckPersonWriteSteps(ctx context.Context, client *gramps.Client, steps []Step) error {
	lookup := resource.NewLookup(client)
	for _, step := range steps {
		if step.Type == resource.Events {
			if err := lookup.Remember(step.Type, step.After); err != nil {
				return err
			}
		}
	}
	for _, step := range steps {
		if step.Type == resource.People && step.Before != nil {
			if err := CheckPersonWrite(ctx, lookup, step.After); err != nil {
				return err
			}
		}
	}
	return nil
}

func NativePrimaryIndices(ctx context.Context, lookup *resource.Lookup, person resource.Object) (map[string]int, error) {
	refs, _, err := person.ObjectsField("event_ref_list")
	if err != nil {
		return nil, err
	}
	handles := []string{}
	for _, ref := range refs {
		if ref.Str("role") == "Primary" {
			handles = append(handles, ref.Str("ref"))
		}
	}
	kind := resource.Events
	if err := lookup.Batch(ctx, kind, handles); err != nil {
		return nil, err
	}
	indices := map[string]int{"birth_ref_index": -1, "death_ref_index": -1}
	for i, ref := range refs {
		if ref.Str("role") != "Primary" {
			continue
		}
		event, err := lookup.ByHandle(ctx, kind, ref.Str("ref"))
		if err != nil {
			return nil, err
		}
		field := ""
		switch event.Str("type") {
		case "Birth":
			field = "birth_ref_index"
		case "Death":
			field = "death_ref_index"
		}
		if selected, vital := indices[field]; vital && selected == -1 {
			indices[field] = i
		}
	}
	return indices, nil
}

// PersonWithNativeDefaults expands native defaults for partial event references
// and names. Only known constructor defaults are expanded; new unknown fields and nonempty
// metadata are never accepted as normalization of omitted planned fields.
func PersonWithNativeDefaults(person resource.Object) (resource.Object, error) {
	expected, err := resource.Clone(person)
	if err != nil {
		return nil, err
	}
	refs, _, err := expected.ObjectsField("event_ref_list")
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		SetMissing(ref, map[string]any{"attribute_list": []any{}, "citation_list": []any{}, "note_list": []any{}, "private": false})
	}
	for _, ref := range resource.List(expected["media_list"]) {
		SetMissing(ref, MediaRefDefaults())
	}
	for _, attribute := range resource.List(expected["attribute_list"]) {
		SetMissing(attribute, map[string]any{"citation_list": []any{}, "note_list": []any{}, "private": false})
	}
	names := resource.List(expected["alternate_names"])
	if name := expected.Obj("primary_name"); name != nil {
		names = append(names, name)
	}
	for _, name := range names {
		defaults := map[string]any{
			"first_name": "", "surname_list": []any{}, "nick": "", "suffix": "", "title": "",
			"call": "", "famnick": "", "group_as": "", "sort_as": 0, "display_as": 0,
			"type": "Birth Name", "note_list": []any{}, "citation_list": []any{}, "private": false,
			"date": map[string]any{"calendar": 0, "dateval": []any{0, 0, 0, false}, "format": nil, "modifier": 0, "newyear": 0, "quality": 0, "sortval": 0, "text": "", "year": 0},
		}
		SetMissing(name, defaults)
		for _, surname := range resource.List(name["surname_list"]) {
			SetMissing(surname, map[string]any{"connector": "", "origintype": "", "prefix": ""})
		}
	}
	// Normalize constructor numbers to the same exact JSON representation used
	// by saved and freshly decoded snapshots before comparing them.
	expected, err = resource.Clone(expected)
	if err != nil {
		return nil, err
	}
	return expected, nil
}

// MediaRefDefaults returns the native MediaRef constructor defaults.
func MediaRefDefaults() map[string]any {
	return map[string]any{"attribute_list": []any{}, "citation_list": []any{}, "note_list": []any{}, "rect": []any{}, "private": false}
}

// SetMissing adds defaults only for absent fields; supplied values, including
// null and unknown metadata, are never replaced.
func SetMissing(object, defaults map[string]any) {
	for field, value := range defaults {
		if _, present := object[field]; !present {
			object[field] = value
		}
	}
}
