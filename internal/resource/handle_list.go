package resource

import (
	"context"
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
	Remove    bool
}

// HandleListOperations holds parsed additions and removals in resolution order.
type HandleListOperations struct {
	Entries   []HandleListOperation
	firstSeen bool
}

func ParseHandleListOperations(kind Type, adds, removes []string) (HandleListOperations, error) {
	return parseHandleListOperations(kind, "", adds, removes)
}

func ParseItemHandleListOperations(kind Type, list string, adds, removes []string) (HandleListOperations, error) {
	return parseHandleListOperations(kind, list, adds, removes)
}

func parseHandleListOperations(kind Type, list string, adds, removes []string) (HandleListOperations, error) {
	operations := HandleListOperations{firstSeen: list != ""}
	for i, assignments := range [][]string{adds, removes} {
		for _, assignment := range assignments {
			op, err := parseHandleListOperation(kind, list, assignment)
			if err != nil {
				return HandleListOperations{}, err
			}
			op.Remove = i == 1
			operations.Entries = append(operations.Entries, op)
		}
	}
	return operations, nil
}

// parseHandleListOperation checks the entire path against the pinned schema.
// It never admits reciprocal links.
func parseHandleListOperation(kind Type, list, assignment string) (HandleListOperation, error) {
	path, ref, assigned := strings.Cut(assignment, "=")
	target, supported := HandleListTarget(path[strings.LastIndexByte(path, '.')+1:])
	if list != "" {
		if !assigned || ref == "" || !supported {
			return HandleListOperation{}, fault.InvalidInput(fmt.Errorf("item list edit %q must be a note/citation/tag list=ID|HANDLE", assignment))
		}
		if _, err := WritableItemPath(kind, list, path); err != nil {
			return HandleListOperation{}, err
		}
	} else {
		if !assigned || path == "" || ref == "" {
			return HandleListOperation{}, invalidHandleListAssignment(assignment)
		}
		if !supported {
			return HandleListOperation{}, fault.InvalidInput(fmt.Errorf("%s is not a note, citation or tag handle list; relationship/link objects require a dedicated workflow", path))
		}
		if _, err := WritablePath(kind, path); err != nil {
			return HandleListOperation{}, err
		}
	}
	return HandleListOperation{Path: path, Ref: ref, Target: target}, nil
}

// Apply resolves the operation targets before editing any list. Record paths
// are edited in sorted order, and item paths in the order of first use.
func (o HandleListOperations) Apply(ctx context.Context, lookup *Lookup, record Object) error {
	type edit struct{ add, remove []string }
	edits := map[string]*edit{}
	var paths []string
	for _, op := range o.Entries {
		if op.Ref == "" {
			return invalidHandleListAssignment(op.Path + "=")
		}
		target, err := lookup.borrow(ctx, op.Target, op.Ref)
		if err != nil {
			return err
		}
		item := edits[op.Path]
		if item == nil {
			item = &edit{}
			edits[op.Path] = item
			paths = append(paths, op.Path)
		}
		if op.Remove {
			item.remove = append(item.remove, target.Str("handle"))
		} else {
			item.add = append(item.add, target.Str("handle"))
		}
	}
	if !o.firstSeen {
		slices.Sort(paths)
	}
	for _, path := range paths {
		item := edits[path]
		if err := EditHandleList(record, path, item.add, item.remove); err != nil {
			return err
		}
	}
	return nil
}

func invalidHandleListAssignment(assignment string) error {
	return fault.InvalidInput(fmt.Errorf("list operation %q must be list=ID|HANDLE", assignment))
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
