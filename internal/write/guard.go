package write

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// CheckOriginal refuses to write a record changed on the server since before
// was read.
func CheckOriginal(ctx context.Context, client *gramps.Client, kind resource.Type, before resource.Object) error {
	handle := before.Str("handle")
	current, err := resource.Stored(ctx, client, kind, handle)
	if err != nil {
		return fmt.Errorf("cannot check %s %s before updating: %w", kind.Singular, handle, err)
	}
	return checkUnchanged(kind, before, current)
}

func checkOriginalGroup(ctx context.Context, client *gramps.Client, pending []Step) error {
	first := pending[0]
	kind := first.Type
	if len(pending) == 1 {
		if err := CheckOriginal(ctx, client, kind, first.Before); err != nil {
			return fmt.Errorf("%s: %w", first.label(), err)
		}
		return nil
	}
	handles := make([]string, len(pending))
	for i, step := range pending {
		handles[i] = step.Before.Str("handle")
	}
	batch, err := resource.StoredBatch(ctx, client, kind, handles, nil, nil)
	if err != nil {
		return fmt.Errorf("checking %s: %w", kind.Name, err)
	}
	for i, step := range pending {
		if batch[handles[i]] == nil {
			return fmt.Errorf("%s: record missing or private", step.label())
		}
		if err := checkUnchanged(kind, step.Before, batch[handles[i]]); err != nil {
			return fmt.Errorf("%s: %w", step.label(), err)
		}
	}
	return nil
}

func checkUnchanged(kind resource.Type, before, current resource.Object) error {
	handle := before.Str("handle")
	if handle == "" || current.Str("handle") != handle {
		return errors.New("an update needs the original and current records with the same handle")
	}
	field, err := SnapshotDifference(before, current, false)
	if err != nil {
		return err
	}
	if field != "" {
		return fault.StaleReview(fmt.Errorf("%s %s (handle %s) changed since it was read (field %s)", kind.Singular, before.Str("gramps_id"), handle, kind.Kind().FieldLabel(field)))
	}
	return nil
}

// changedValues returns the values after changes, nesting into changed
// objects so unrelated server defaults may normalize. A changed list remains
// an exact list.
func changedValues(before, after resource.Object) resource.Object {
	out := resource.Object{}
	for key, value := range after {
		if reflect.DeepEqual(value, before[key]) {
			continue
		}
		object, nested := value.(map[string]any)
		old, existed := before[key].(map[string]any)
		if nested && existed {
			out[key] = changedValues(old, object)
		} else {
			out[key] = value
		}
	}
	return out
}

// PlannedMismatch returns the first planned field missing from or different in
// actual, ignoring the change stamp and response sections the server maintains.
func PlannedMismatch(expected, actual resource.Object) (string, error) {
	fields, err := resource.Clone(expected)
	if err != nil {
		return "", err
	}
	delete(fields, "change")
	for _, key := range schema.ResponseSections {
		delete(fields, key)
	}
	return MismatchedField(map[string]any(fields), map[string]any(actual), ""), nil
}

// MismatchedField returns the first expected field missing from or different
// in actual. Gramps strips _class on reads and may add nested defaults.
func MismatchedField(expected, actual any, path string) string {
	switch want := expected.(type) {
	case map[string]any:
		got, ok := actual.(map[string]any)
		if !ok {
			return path
		}
		for _, key := range slices.Sorted(maps.Keys(want)) {
			if key == "_class" {
				continue
			}
			field := key
			if path != "" {
				field = path + "." + key
			}
			value, exists := got[key]
			if !exists {
				return field
			}
			if mismatch := MismatchedField(want[key], value, field); mismatch != "" {
				return mismatch
			}
		}
	case []any:
		got, ok := actual.([]any)
		if !ok || len(want) != len(got) {
			return path
		}
		for i, value := range want {
			if mismatch := MismatchedField(value, got[i], fmt.Sprintf("%s[%d]", path, i)); mismatch != "" {
				return mismatch
			}
		}
	default:
		if !reflect.DeepEqual(expected, actual) {
			return path
		}
	}
	return ""
}

func MatchesPlanned(expected, actual resource.Object) bool {
	field, err := PlannedMismatch(expected, actual)
	return err == nil && field == ""
}

// SnapshotDifference is symmetric, so newly added unknown fields also count
// as intervening edits. Display-only fields and _class markers never
// participate in conflicts. Cloning normalizes locally built values to the
// decoded JSON types that mismatchedField compares.
func SnapshotDifference(expected, actual resource.Object, ignoreManaged bool) (string, error) {
	before, err := resource.Clone(expected)
	if err != nil {
		return "", err
	}
	after, err := resource.Clone(actual)
	if err != nil {
		return "", err
	}
	for _, field := range schema.ResponseSections {
		delete(before, field)
		delete(after, field)
	}
	if ignoreManaged {
		delete(before, "change")
		delete(after, "change")
	}
	field := MismatchedField(map[string]any(before), map[string]any(after), "")
	if field == "" {
		field = MismatchedField(map[string]any(after), map[string]any(before), "")
	}
	return field, nil
}
