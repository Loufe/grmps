package write

import (
	"context"
	"errors"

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

// Prepare validates the edit and returns the write without contacting the server.
func (o ItemEdit) Prepare() (func(context.Context, Runtime) (MutationResult, error), error) {
	if err := resource.ValidateItemSelector(o.Selector); err != nil {
		return nil, err
	}
	patch, err := resource.PrepareItemPatch(o.Kind, o.List, o.Input, o.Sets)
	if err != nil {
		return nil, fault.InvalidInput(err)
	}
	changes := len(o.Input) + len(o.Sets) + len(o.Adds) + len(o.Removes)
	if o.Remove && changes > 0 {
		return nil, fault.InvalidInput(errors.New("--delete cannot be combined with item patches or list edits"))
	}
	if !o.Remove && changes == 0 {
		return nil, fault.InvalidInput(errors.New("supply --input, --set, --add/--remove or --delete"))
	}
	if o.Remove && o.List == "event_ref_list" {
		return nil, fault.InvalidInput(errors.New("event removal requires events detach or people detach-event to maintain vital indexes"))
	}
	handles, err := resource.ParseItemHandleListOperations(o.Kind, o.List, o.Adds, o.Removes)
	if err != nil {
		return nil, err
	}
	mutation := MutationInput{Kind: o.Kind, Ref: o.Ref, DryRun: o.DryRun}
	prepare := func(ctx context.Context, lookup *resource.Lookup, record resource.Object) (resource.Object, error) {
		var transform func(resource.Object) (resource.Object, error)
		if !o.Remove {
			transform = func(before resource.Object) (resource.Object, error) {
				after, err := patch.Apply(ctx, lookup, before)
				if err != nil {
					return nil, err
				}
				return after, handles.Apply(ctx, lookup, after)
			}
		}
		return record, resource.EditSelectedItem(record, o.List, o.Selector, transform)
	}
	return func(ctx context.Context, runtime Runtime) (MutationResult, error) {
		return runtime.MutatePrepared(ctx, mutation, prepare)
	}, nil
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
