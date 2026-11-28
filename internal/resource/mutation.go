package resource

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// MutationPatch composes input, typed overrides and ordered --set assignments.
// Objects merge by leaf; arrays replace explicitly. The result owns all values.
func MutationPatch(t Type, input, fields Object, assignments []string) (Object, error) {
	root, err := schema.Record(t.Kind())
	if err != nil {
		return nil, err
	}
	return mutationPatchSchema(t, root, input, fields, assignments, "")
}

func mutationPatchSchema(t Type, root *schema.Node, input, fields Object, assignments []string, prefix string) (Object, error) {
	patch := Object{}
	for _, layer := range []Object{input, fields} {
		owned, err := Clone(layer)
		if err != nil {
			return nil, fault.InvalidInput(err)
		}
		if owned == nil {
			continue
		}
		if _, err := normalizeReadableInput(root, map[string]any(owned), prefix, t); err != nil {
			return nil, fault.InvalidInput(err)
		}
		if err := schema.Validate(t.Kind(), root, map[string]any(owned), prefix); err != nil {
			return nil, fault.InvalidInput(err)
		}
		mergePatch(map[string]any(patch), map[string]any(owned))
	}
	for _, assignment := range assignments {
		path, text, ok := strings.Cut(assignment, "=")
		if !ok || path == "" {
			return nil, fault.InvalidInput(fmt.Errorf("assignment %q must be path=value", assignment))
		}
		property, err := fieldPath(root, path)
		if err != nil {
			return nil, fault.InvalidInput(err)
		}
		var value any
		number, readable := schema.ReadableInteger(t.Kind(), prefix+path, text)
		switch {
		case readable:
			value = number
		case (property.Type == "string" || property.Name == "Date" && !strings.HasPrefix(strings.TrimSpace(text), "{")) && !strings.HasPrefix(text, `"`):
			value = text
		case jsoninput.Decode([]byte(text), &value) != nil:
			return nil, fault.InvalidInput(fmt.Errorf("%s needs a JSON %s value", path, property.Type))
		}
		value, err = normalizeReadableInput(property, value, prefix+path, t)
		if err != nil {
			return nil, fault.InvalidInput(err)
		}
		one := nestedField(path, value)
		if err := schema.Validate(t.Kind(), root, one, prefix); err != nil {
			return nil, fault.InvalidInput(err)
		}
		mergePatch(map[string]any(patch), one)
	}
	return patch, nil
}

// WritablePath resolves a dot-separated field path in kind's record schema,
// refusing it when any level is read-only or owned by a dedicated workflow.
func WritablePath(kind Type, path string) (*schema.Node, error) {
	root, err := schema.Record(kind.Kind())
	if err != nil {
		return nil, fault.InvalidInput(err)
	}
	return writablePath(kind, root, path, "")
}

// WritableItemPath resolves path within one item of kind's object list.
func WritableItemPath(kind Type, list, path string) (*schema.Node, error) {
	item, err := itemSchema(kind, list)
	if err != nil {
		return nil, err
	}
	return writablePath(kind, item, path, list+"[].")
}

func writablePath(t Type, root *schema.Node, path, prefix string) (*schema.Node, error) {
	property, err := fieldPath(root, path)
	if err != nil {
		return nil, fault.InvalidInput(err)
	}
	// Validate applies the protection checks at every level of the path; a
	// null leaf has no value of its own to check.
	if err := schema.Validate(t.Kind(), root, nestedField(path, nil), prefix); err != nil {
		return nil, fault.InvalidInput(err)
	}
	return property, nil
}

// fieldPath resolves a dot-separated path of object fields.
func fieldPath(root *schema.Node, path string) (*schema.Node, error) {
	property := root
	for _, part := range strings.Split(path, ".") {
		resolved, err := schema.Resolve(property)
		if err != nil {
			return nil, err
		}
		if resolved.Type != "object" || part == "" || part == "_class" || resolved.Properties[part] == nil {
			return nil, fmt.Errorf("unknown or non-object field path %q; use dot-separated object fields, or TYPE edit-item for an item in a list", path)
		}
		property = resolved.Properties[part]
	}
	return schema.Resolve(property)
}

// nestedField places value at a dot-separated path in new objects.
func nestedField(path string, value any) map[string]any {
	parts := strings.Split(path, ".")
	root := map[string]any{}
	object := root
	for _, part := range parts[:len(parts)-1] {
		child := map[string]any{}
		object[part] = child
		object = child
	}
	object[parts[len(parts)-1]] = value
	return root
}

// DecodeMutationInput rejects arrays, null and trailing JSON before any reads.
func DecodeMutationInput(data []byte) (Object, error) {
	var input Object
	if jsoninput.Decode(data, &input) != nil || input == nil {
		return nil, fault.InvalidInput(errors.New("input needs one JSON object"))
	}
	return input, nil
}

// ApplyPatch owns its result and preserves omitted metadata on retained links.
// The validated patch stays separate from the merged result, so metadata
// copied from retained links is never checked as supplied input.
func ApplyPatch(t Type, before, patch Object) (Object, error) {
	owned, err := Clone(patch)
	if err != nil {
		return nil, fault.InvalidInput(err)
	}
	if err := schema.ValidatePatch(t.Kind(), owned); err != nil {
		return nil, err
	}
	after, err := Clone(before)
	if err != nil {
		return nil, err
	}
	if after == nil {
		after = Object{}
	}
	merged, err := Clone(owned)
	if err != nil {
		return nil, err
	}
	mergePatch(map[string]any(after), map[string]any(merged))
	if err := preserveReferenceFields(before, after, owned, ""); err != nil {
		return nil, err
	}
	root, err := schema.Record(t.Kind())
	if err != nil {
		return nil, err
	}
	if err := validateChangedDates(root, map[string]any(after), map[string]any(owned)); err != nil {
		return nil, err
	}
	if t == Notes && owned["text"] != nil {
		if err := normalizeTextStyles(after.Obj("text")); err != nil {
			return nil, err
		}
	}
	if t == People && owned["event_ref_list"] != nil {
		if err := ProtectPrimaryEvents(before, after); err != nil {
			return nil, err
		}
	}
	return after, nil
}

// ProtectPrimaryEvents keeps birth/death indexes owned by the composed event workflow.
// A generic list replacement must not make an existing index select a different event/role.
func ProtectPrimaryEvents(before, after Object) error {
	if reflect.DeepEqual(before["event_ref_list"], after["event_ref_list"]) {
		return nil
	}
	old, _, err := before.ObjectsField("event_ref_list")
	if err != nil {
		return err
	}
	current, _, err := after.ObjectsField("event_ref_list")
	if err != nil {
		return err
	}
	indices, err := PrimaryEventIndices(before, len(old))
	if err != nil {
		return err
	}
	for _, field := range PrimaryEventFields {
		index := indices[field]
		if index < 0 {
			continue
		}
		if index >= len(current) || old[index].Str("ref") != current[index].Str("ref") || old[index].Str("role") != current[index].Str("role") {
			return fmt.Errorf("event_ref_list replacement changes %s; primary birth/death links require a composed workflow", field)
		}
	}
	return nil
}

// Only visit patched fields: untouched lists may contain repeated targets with
// different roles and must remain byte-for-byte unchanged.
func preserveReferenceFields(before, after, patch Object, path string) error {
	for _, key := range slices.Sorted(maps.Keys(patch)) {
		value := after[key]
		field := key
		if path != "" {
			field = path + "." + key
		}
		switch updated := value.(type) {
		case map[string]any:
			if err := preserveReferenceFields(before.Obj(key), updated, patch.Obj(key), field); err != nil {
				return err
			}
		case []any:
			previous, _ := before[key].([]any)
			for i, item := range updated {
				object, ok := item.(map[string]any)
				if !ok {
					continue
				}
				merged, err := preserveReferenceItem(previous, object, field, i)
				if err != nil {
					return err
				}
				updated[i] = merged
			}
		}
	}
	return nil
}

// preserveReferenceItem merges a patched reference object into the unique
// previous reference with the same ref or handle, keeping its unpatched fields.
func preserveReferenceItem(previous []any, object map[string]any, field string, index int) (map[string]any, error) {
	for _, idKey := range []string{"ref", "handle"} {
		id, ok := object[idKey].(string)
		if !ok || id == "" {
			continue
		}
		var retained Object
		for _, old := range previous {
			if record, ok := old.(map[string]any); ok && record[idKey] == id {
				if retained != nil {
					return nil, fault.Ambiguous(fmt.Errorf("%s has multiple references to %s; select a specific link before replacing it", field, id))
				}
				retained = record
			}
		}
		if retained == nil {
			return object, nil
		}
		copy, err := Clone(retained)
		if err != nil {
			return nil, err
		}
		mergePatch(copy, object)
		if err := preserveReferenceFields(retained, copy, object, fmt.Sprintf("%s[%d]", field, index)); err != nil {
			return nil, err
		}
		return map[string]any(copy), nil
	}
	return object, nil
}

func mergePatch(record, patch map[string]any) {
	for _, key := range slices.Sorted(maps.Keys(patch)) {
		value := patch[key]
		if object, ok := value.(map[string]any); ok {
			existing, ok := record[key].(map[string]any)
			if !ok {
				existing = map[string]any{}
				record[key] = existing
			}
			mergePatch(existing, object)
		} else {
			record[key] = value
		}
	}
}
