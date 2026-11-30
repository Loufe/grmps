package resource

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func LinkListTarget(field string) (Type, bool) {
	target, ok := editableLinkLists[field]
	return target, ok
}

type LinkOperation struct {
	Path, Action string
	Target       Type
	Match, Value Object
}

// ParseLinkOperation accepts path=OBJECT for add/remove, or
// path={"match":OBJECT,"value":PATCH} for replacement. Selectors are partial
// known-field objects with a required target; replacement fields merge.
func ParseLinkOperation(kind Type, action, assignment string) (LinkOperation, error) {
	path, input, ok := strings.Cut(assignment, "=")
	if !ok || path == "" {
		return LinkOperation{}, fault.InvalidInput(fmt.Errorf("link operation %q must be list=JSON", assignment))
	}
	object, err := DecodeMutationInput([]byte(input))
	if err != nil {
		return LinkOperation{}, fault.InvalidInput(fmt.Errorf("%s: link input needs one JSON object", path))
	}
	return NewLinkOperation(kind, action, path, object)
}

// NewLinkOperation normalizes structured link input without converting it to
// command-line syntax. The operation owns its match and replacement values.
func NewLinkOperation(kind Type, action, path string, input Object) (LinkOperation, error) {
	parts := strings.Split(path, ".")
	target, ok := LinkListTarget(parts[len(parts)-1])
	if !ok {
		return LinkOperation{}, fault.InvalidInput(fmt.Errorf("%s is not a supported reference list; child links require the reciprocal family workflow", path))
	}
	// Layered input tolerates unknown fields; preserve the assignment parser's explicit path check.
	if _, err := WritablePath(kind, path); err != nil {
		return LinkOperation{}, err
	}
	object, err := Clone(input)
	if err != nil {
		return LinkOperation{}, err
	}
	op := LinkOperation{Path: path, Action: action, Target: target}
	switch action {
	case "add":
		op.Value = object
		op.Match = linkIdentity(parts[len(parts)-1], object)
		for list, field := range map[string]string{"event_ref_list": "role", "person_ref_list": "rel"} {
			if parts[len(parts)-1] == list && object.Str(field) == "" {
				return LinkOperation{}, fault.InvalidInput(fmt.Errorf("%s additions need an explicit %s", path, field))
			}
		}
	case "remove":
		op.Match = object
	case "replace":
		if len(object) != 2 || object.Obj("match") == nil || object.Obj("value") == nil || len(object.Obj("value")) == 0 {
			return LinkOperation{}, fault.InvalidInput(fmt.Errorf("%s replacement needs {\"match\":{\"ref\":\"ID|HANDLE\",...},\"value\":{...}}", path))
		}
		op.Match, op.Value = object.Obj("match"), object.Obj("value")
	default:
		return LinkOperation{}, fault.InvalidInput(fmt.Errorf("unknown link operation %s", action))
	}
	if op.Match.Str("ref") == "" {
		return LinkOperation{}, fault.InvalidInput(fmt.Errorf("%s selector needs a target ref", path))
	}
	if ref, exists := op.Value["ref"]; exists && ref == "" {
		return LinkOperation{}, fault.InvalidInput(fmt.Errorf("%s replacement ref cannot be empty", path))
	}
	for i, item := range []Object{op.Match, op.Value} {
		if item == nil {
			continue
		}
		patch, err := MutationPatch(kind, nestedField(path, []any{map[string]any(item)}), nil, nil)
		if err != nil {
			return LinkOperation{}, fault.InvalidInput(err)
		}
		if i == 0 {
			if err := knownSelectorFields(kind, patch); err != nil {
				return LinkOperation{}, fault.InvalidInput(err)
			}
		}
		for _, part := range parts[:len(parts)-1] {
			patch = patch.Obj(part)
		}
		canonical := List(patch[parts[len(parts)-1]])[0]
		if i == 0 {
			op.Match = canonical
		} else {
			op.Value = canonical
		}
	}
	return op, nil
}

func knownSelectorFields(kind Type, patch Object) error {
	root, err := schema.Record(kind.Kind())
	if err != nil {
		return err
	}
	return schema.KnownFields(kind.Kind(), root, map[string]any(patch), "")
}

// EditLink operates on an owned record with already resolved reference handles.
// A selector must identify at most one link. Replacement preserves all omitted
// known/unknown fields, even when its target or role changes.
func EditLink(record Object, op LinkOperation) error {
	parent, key, err := record.parent(op.Path, op.Action == "add")
	if err != nil {
		return fmt.Errorf("%s: %w", op.Path, err)
	}
	if parent == nil {
		if op.Action == "remove" {
			return nil
		}
		return fmt.Errorf("no link matches %s", op.Path)
	}
	items, _, err := parent.ArrayField(key)
	if err != nil {
		return fmt.Errorf("%s: %w", op.Path, err)
	}
	index, err := matchingLinkIndex(items, op)
	if err != nil {
		return err
	}
	switch op.Action {
	case "remove":
		if index >= 0 {
			parent[key] = slices.Delete(items, index, index+1)
		}
	case "add":
		if index >= 0 {
			if !matchesLink(op.Value, items[index].(map[string]any)) {
				return fmt.Errorf("%s already has this link with different fields; use --link-replace", op.Path)
			}
			return nil
		}
		value, err := Clone(op.Value)
		if err != nil {
			return err
		}
		if value["date"] != nil {
			if err := dates.ValidateDate(value.Obj("date")); err != nil {
				return err
			}
		}
		parent[key] = append(items, map[string]any(value))
	case "replace":
		if index < 0 {
			return fmt.Errorf("no link matches %s", op.Path)
		}
		value, err := Clone(op.Value)
		if err != nil {
			return err
		}
		current, err := Clone(items[index].(map[string]any))
		if err != nil {
			return err
		}
		mergePatch(current, value)
		if value["date"] != nil {
			if err := dates.ValidateDate(current.Obj("date")); err != nil {
				return err
			}
		}
		identity := linkIdentity(key, current)
		for i, item := range items {
			if i != index && matchesLink(identity, item.(map[string]any)) {
				return fmt.Errorf("%s replacement duplicates another reference; choose a distinct target, role or relationship", op.Path)
			}
		}
		items[index] = map[string]any(current)
	default:
		return fmt.Errorf("unknown link operation %s", op.Action)
	}
	return nil
}

func linkIdentity(list string, object Object) Object {
	identity := Object{"ref": object["ref"]}
	for _, field := range map[string][]string{"event_ref_list": {"role"}, "child_ref_list": {"frel", "mrel"}, "person_ref_list": {"rel"}, "media_list": {"rect"}, "reporef_list": {"call_number", "media_type"}, "placeref_list": {"date"}}[list] {
		if value, exists := object[field]; exists {
			identity[field] = value
		}
	}
	return identity
}

func matchesLink(selector Object, actual Object) bool {
	for _, key := range slices.Sorted(maps.Keys(selector)) {
		if key == "_class" {
			continue
		}
		want, got := selector[key], actual[key]
		if object, ok := want.(map[string]any); ok {
			if child, ok := got.(map[string]any); !ok || !matchesLink(object, child) {
				return false
			}
		} else if !reflect.DeepEqual(want, got) {
			return false
		}
	}
	return true
}

func matchingLinkIndex(items []any, op LinkOperation) (int, error) {
	index := -1
	for i, item := range items {
		object, ok := item.(map[string]any)
		if !ok || Object(object).Str("ref") == "" {
			return -1, fmt.Errorf("%s[%d] must be a reference object", op.Path, i)
		}
		if matchesLink(op.Match, object) {
			if index >= 0 {
				return -1, fault.Ambiguous(fmt.Errorf("multiple links match %s; include a role, relationship or other distinguishing field in the selector", op.Path))
			}
			index = i
		}
	}
	return index, nil
}
