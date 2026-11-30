package resource

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource/schema"
)

type AttributeEdits struct{ Set, Remove []string }

func (e AttributeEdits) Validate(kind Type) error {
	if len(e.Set)+len(e.Remove) == 0 {
		return nil
	}
	if _, err := WritablePath(kind, "attribute_list"); err != nil {
		return fault.InvalidInput(fmt.Errorf("%s does not support attribute editing: %w", kind.Name, err))
	}
	for _, assignment := range e.Set {
		typ, _, ok := strings.Cut(assignment, "=")
		if !ok || strings.TrimSpace(typ) == "" {
			return fault.InvalidInput(fmt.Errorf("attribute %q must be TYPE=VALUE", assignment))
		}
		if slices.Contains(e.Remove, strings.TrimSpace(typ)) {
			return fault.InvalidInput(fmt.Errorf("cannot set and remove attribute %q", strings.TrimSpace(typ)))
		}
	}
	for _, typ := range e.Remove {
		if strings.TrimSpace(typ) == "" || typ != strings.TrimSpace(typ) {
			return fault.InvalidInput(fmt.Errorf("attribute type %q must be nonempty without surrounding whitespace", typ))
		}
	}
	return nil
}

// EditAttributes changes one exact type while retaining all other entries and
// all metadata on the selected attribute. Duplicate types are never guessed.
func EditAttributes(kind Type, record Object, edits AttributeEdits) error {
	if err := edits.Validate(kind); err != nil {
		return err
	}
	if len(edits.Set)+len(edits.Remove) == 0 {
		return nil
	}
	items, _, err := record.ObjectsField("attribute_list")
	if err != nil {
		return err
	}
	unique := func(typ string) error {
		if count := len(slices.DeleteFunc(slices.Clone(items), func(item Object) bool { return AttributeType(item) != typ })); count > 1 {
			return fault.Ambiguous(fmt.Errorf("multiple attributes of type %q; select an individual item before editing", typ))
		}
		return nil
	}
	// Resolve every ambiguity before changing even the owned record.
	for _, assignment := range edits.Set {
		typ, _, _ := strings.Cut(assignment, "=")
		if err := unique(strings.TrimSpace(typ)); err != nil {
			return err
		}
	}
	for _, typ := range edits.Remove {
		if err := unique(typ); err != nil {
			return err
		}
	}
	for _, assignment := range edits.Set {
		typ, value, _ := strings.Cut(assignment, "=")
		if err := SetAttribute(record, NewAttribute(kind, strings.TrimSpace(typ), value)); err != nil {
			return err
		}
	}
	if len(edits.Remove) > 0 {
		items, _, _ = record.ObjectsField("attribute_list")
		kept := []any{}
		for _, item := range items {
			if !slices.Contains(edits.Remove, AttributeType(item)) {
				kept = append(kept, map[string]any(item))
			}
		}
		if len(kept) != len(items) {
			record["attribute_list"] = kept
		}
	}
	return nil
}

// NewAttribute builds a public native attribute of the class kind stores.
func NewAttribute(kind Type, typ, value string) Object {
	return Object{"_class": schema.NativeClass(kind.Kind(), "Attribute"), "private": false, "type": typ, "value": value}
}

// SetAttribute updates a unique native attribute, retaining its metadata.
func SetAttribute(record Object, attr Object) error {
	items, _, err := record.ObjectsField("attribute_list")
	if err != nil {
		return err
	}
	var selected Object
	for _, item := range items {
		if AttributeType(item) == attr.Str("type") {
			if selected != nil {
				return fault.Ambiguous(fmt.Errorf("record has multiple %s attributes; resolve the ambiguity before updating", attr.Str("type")))
			}
			selected = item
		}
	}
	if selected != nil {
		selected["value"] = attr["value"]
	} else {
		list, _ := record["attribute_list"].([]any)
		record["attribute_list"] = append(list, map[string]any(attr))
	}
	return nil
}

// AttributeType reads an attribute type stored as a string or as {"string": ...}.
func AttributeType(attr Object) string {
	if kind := attr.Str("type"); kind != "" {
		return kind
	}
	return attr.Obj("type").Str("string")
}

// AttributeValue reads the first matching native attribute value.
func AttributeValue(record Object, kind string) string {
	for _, item := range List(record["attribute_list"]) {
		if AttributeType(item) == kind {
			return item.Str("value")
		}
	}
	return ""
}
