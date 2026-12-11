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
func (o ItemEdit) Prepare() (MutationRunner, error) {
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

// Prepare validates the order and returns the write without contacting the server.
func (o ItemOrder) Prepare() (MutationRunner, error) {
	var apply resource.ItemOrderFunc
	var err error
	if o.Move {
		apply, err = resource.PrepareItemMove(o.Kind, o.List, o.Selector, o.Position)
	} else {
		apply, err = resource.PrepareItemInsertion(o.Kind, o.List, o.Input, o.Sets, o.Position)
	}
	if err != nil {
		return nil, err
	}
	mutation := MutationInput{Kind: o.Kind, Ref: o.Ref, DryRun: o.DryRun}
	return func(ctx context.Context, runtime Runtime) (MutationResult, error) {
		return runtime.MutatePrepared(ctx, mutation, func(ctx context.Context, lookup *resource.Lookup, record resource.Object) (resource.Object, error) {
			return record, apply(ctx, lookup, record)
		})
	}, nil
}
