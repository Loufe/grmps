package resource

import (
	"maps"

	"github.com/Loufe/grmps/internal/dates"
	"reflect"
	"slices"

	"github.com/Loufe/grmps/internal/resource/schema"
)

// Changes lists changed fields; lists, native dates and object type
// replacements are shown as whole values. Added objects use leaf paths unless
// they have no stored fields. Additions omit from and removals omit to,
// distinguishing absence from null.
func Changes(before, after Object) []Object {
	return changes(before, after, "", true)
}

// ComponentChanges lists changed fields like Changes, but descends into
// native dates, so changes to different parts of one date stay distinct.
func ComponentChanges(before, after Object) []Object {
	return changes(before, after, "", false)
}

func changes(before, after Object, prefix string, wholeDates bool) []Object {
	out := []Object{}
	keys := map[string]bool{}
	for key := range before {
		keys[key] = true
	}
	for key := range after {
		keys[key] = true
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		if key == "_class" || prefix == "" && slices.Contains(schema.ServerManaged, key) {
			continue
		}
		old, hadBefore := before[key]
		value, hadAfter := after[key]
		if hadBefore == hadAfter && reflect.DeepEqual(old, value) {
			continue
		}
		field := key
		if prefix != "" {
			field = prefix + "." + key
		}
		previous, oldObject := old.(map[string]any)
		nested, newObject := value.(map[string]any)
		if newObject && (oldObject || !hadBefore) {
			children := changes(previous, nested, field, wholeDates)
			whole := wholeDates && len(children) > 0 && (dates.IsNative(old) || dates.IsNative(value))
			if !whole && (oldObject || len(children) > 0) {
				out = append(out, children...)
				continue
			}
		}
		change := Object{"field": field}
		if hadBefore {
			change["from"] = old
		}
		if hadAfter {
			change["to"] = value
		}
		out = append(out, change)
	}
	return out
}
