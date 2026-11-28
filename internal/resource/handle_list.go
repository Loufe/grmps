package resource

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

// HandleListTarget describes lists of plain handles, rather than link objects.
func HandleListTarget(field string) (Type, bool) {
	target, ok := editableHandleLists[field]
	return target, ok
}

type HandleListOperation struct {
	Path, Ref string
	Target    Type
}

// ParseHandleListOperation checks the entire path against the pinned schema
// before a command resolves any targets. It never admits reciprocal links.
func ParseHandleListOperation(kind Type, assignment string) (HandleListOperation, error) {
	path, ref, ok := strings.Cut(assignment, "=")
	if !ok || path == "" || ref == "" {
		return HandleListOperation{}, fault.InvalidInput(fmt.Errorf("list operation %q must be list=ID|HANDLE", assignment))
	}
	parts := strings.Split(path, ".")
	target, ok := HandleListTarget(parts[len(parts)-1])
	if !ok {
		return HandleListOperation{}, fault.InvalidInput(fmt.Errorf("%s is not a note, citation or tag handle list; relationship/link objects require a dedicated workflow", path))
	}
	if _, err := WritablePath(kind, path); err != nil {
		return HandleListOperation{}, err
	}
	return HandleListOperation{Path: path, Ref: ref, Target: target}, nil
}

// EditHandleList edits an owned JSON object without rebuilding its ancestors.
// Additions and removals are idempotent; existing order/duplicates are retained.
// References must have been resolved and checked by the caller first.
func EditHandleList(record Object, path string, add, remove []string) error {
	for _, handle := range add {
		if slices.Contains(remove, handle) {
			return fmt.Errorf("cannot add and remove handle %s from %s", handle, path)
		}
	}
	parent, key, err := record.parent(path, len(add) > 0)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if parent == nil {
		return nil // Removing from an absent nested list is a no-op.
	}
	handles, _, err := parent.HandlesField(key)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	kept := []any{}
	changed := false
	for _, handle := range handles {
		if slices.Contains(remove, handle) {
			changed = true
		} else {
			kept = append(kept, handle)
		}
	}
	for _, handle := range add {
		if !slices.Contains(kept, any(handle)) {
			kept = append(kept, handle)
			changed = true
		}
	}
	if changed {
		parent[key] = kept
	}
	return nil
}
