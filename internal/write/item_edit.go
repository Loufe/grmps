package write

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

// ItemEdit edits or removes the one repeated object in a record's List that
// matches Selector; other entries are kept.
type ItemEdit struct {
	Kind                resource.Type
	Ref, List, Selector string
	Input               resource.Object
	Sets, Adds, Removes []string
	Remove, DryRun      bool
}

// Validate checks the edit without contacting the server.
func (o ItemEdit) Validate() error {
	if err := resource.ValidateItemSelector(o.Selector); err != nil {
		return fault.InvalidInput(err)
	}
	if _, err := resource.ItemPatch(o.Kind, o.List, o.Input, o.Sets); err != nil {
		return fault.InvalidInput(err)
	}
	changes := len(o.Input) + len(o.Sets) + len(o.Adds) + len(o.Removes)
	if o.Remove && changes > 0 {
		return fault.InvalidInput(errors.New("--delete cannot be combined with item patches or list edits"))
	}
	if !o.Remove && changes == 0 {
		return fault.InvalidInput(errors.New("supply --input, --set, --add/--remove or --delete"))
	}
	if o.Remove && o.List == "event_ref_list" {
		return fault.InvalidInput(errors.New("event removal requires events detach or people detach-event to maintain vital indexes"))
	}
	for _, group := range [][]string{o.Adds, o.Removes} {
		for _, assignment := range group {
			path, ref, ok := strings.Cut(assignment, "=")
			parts := strings.Split(path, ".")
			_, target := resource.HandleListTarget(parts[len(parts)-1])
			if !ok || ref == "" || !target {
				return fault.InvalidInput(fmt.Errorf("item list edit %q must be a note/citation/tag list=ID|HANDLE", assignment))
			}
			if _, err := resource.WritableItemPath(o.Kind, o.List, path); err != nil {
				return err
			}
		}
	}
	return nil
}

// EditItem applies the edit to the selected item, or previews it with DryRun.
func (runtime Runtime) EditItem(ctx context.Context, options ItemEdit) (MutationResult, error) {
	if err := options.Validate(); err != nil {
		return MutationResult{}, err
	}
	patch, err := resource.ItemPatch(options.Kind, options.List, options.Input, options.Sets)
	if err != nil {
		return MutationResult{}, err
	}
	mutation := MutationInput{Kind: options.Kind, Ref: options.Ref, DryRun: options.DryRun}
	return runtime.MutatePrepared(ctx, mutation, func(ctx context.Context, lookup *resource.Lookup, record resource.Object) (resource.Object, error) {
		selected, err := resource.SelectItem(options.Kind, record, options.List, options.Selector)
		if err != nil {
			return nil, err
		}
		if options.Remove {
			if err := resource.ReplaceItem(options.Kind, record, options.List, options.Selector, nil, true); err != nil {
				return nil, err
			}
			return record, nil
		}
		parts := strings.Split(options.List, ".")
		target, _ := resource.LinkListTarget(parts[len(parts)-1])
		if err := resource.ResolveReferences(ctx, lookup, patch, target); err != nil {
			return nil, err
		}
		after, err := resource.ApplyItemPatch(options.Kind, options.List, selected, patch)
		if err != nil {
			return nil, err
		}
		// Resolve all edits before changing the item; apply the shared handle-list
		// transformation with item-relative schema validation already complete.
		adds, removes := map[string][]string{}, map[string][]string{}
		order := []string{}
		for i, group := range [][]string{options.Adds, options.Removes} {
			for _, assignment := range group {
				path, ref, _ := strings.Cut(assignment, "=")
				parts := strings.Split(path, ".")
				kind, _ := resource.HandleListTarget(parts[len(parts)-1])
				linked, err := lookup.Find(ctx, kind, ref)
				if err != nil {
					return nil, err
				}
				if _, ok := adds[path]; !ok {
					order = append(order, path)
					adds[path] = nil
				}
				if i == 0 {
					adds[path] = append(adds[path], linked.Str("handle"))
				} else {
					removes[path] = append(removes[path], linked.Str("handle"))
				}
			}
		}
		for _, path := range order {
			if err := resource.EditHandleList(after, path, adds[path], removes[path]); err != nil {
				return nil, err
			}
		}
		if err := resource.ReplaceItem(options.Kind, record, options.List, options.Selector, after, false); err != nil {
			return nil, err
		}
		return record, nil
	})
}

// ItemOrder inserts a new item into a record's List or, with Move, moves the
// item matching Selector. Position places it; other entries are kept.
type ItemOrder struct {
	Kind                resource.Type
	Ref, List, Selector string
	Position            resource.ItemPosition
	Input               resource.Object
	Sets                []string
	Move, DryRun        bool
}

// Validate checks the order without contacting the server.
func (o ItemOrder) Validate() error {
	_, err := o.insertion()
	return err
}

// insertion validates the order and returns the item to insert, or nil for a
// move.
func (o ItemOrder) insertion() (resource.Object, error) {
	if o.Move {
		return nil, fault.InvalidInput(resource.ValidateItemMove(o.Kind, o.List, o.Selector, o.Position))
	}
	item, err := resource.ItemInsertion(o.Kind, o.List, o.Input, o.Sets)
	if err != nil {
		return nil, fault.InvalidInput(err)
	}
	return item, fault.InvalidInput(o.Position.Validate())
}

// OrderItem inserts or moves the item, or previews it with DryRun.
func (runtime Runtime) OrderItem(ctx context.Context, options ItemOrder) (MutationResult, error) {
	item, err := options.insertion()
	if err != nil {
		return MutationResult{}, err
	}
	mutation := MutationInput{Kind: options.Kind, Ref: options.Ref, DryRun: options.DryRun}
	return runtime.MutatePrepared(ctx, mutation, func(ctx context.Context, lookup *resource.Lookup, record resource.Object) (resource.Object, error) {
		if options.Move {
			return record, resource.MoveItem(options.Kind, record, options.List, options.Selector, options.Position)
		}
		// Each invocation owns the resolved item; options and caller inputs stay reusable.
		value, err := resource.Clone(item)
		if err != nil {
			return nil, err
		}
		if err := resource.ResolveReferences(ctx, lookup, value, resource.Type{}); err != nil {
			return nil, err
		}
		return record, resource.InsertItem(options.Kind, record, options.List, value, options.Position)
	})
}
