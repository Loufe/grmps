package write

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/resource"
)

// EventSort orders one person's or family's event references by date.
type EventSort struct {
	Kind       resource.Type
	Ref        string
	Descending bool
	DryRun     bool
}

// SortEvents reorders the owner's complete event references in one typed
// update, as no endpoint sorts them (server gap: missing operations); primary
// birth and death indexes follow their references. A person
// sort the server would answer by selecting different vital events is refused
// by the person write guard, already in the dry run.
func (runtime Runtime) SortEvents(ctx context.Context, options EventSort) (MutationResult, error) {
	lookup := resource.NewLookup(runtime.Client())
	before, err := lookup.Find(ctx, options.Kind, options.Ref)
	if err != nil {
		return MutationResult{}, err
	}
	refs, _, err := before.ObjectsField("event_ref_list")
	if err != nil {
		return MutationResult{}, err
	}
	handles := make([]string, len(refs))
	for i, ref := range refs {
		handles[i] = ref.Str("ref")
	}
	events, err := resource.StoredBatch(ctx, runtime.Client(), resource.Events, handles, nil, nil)
	if err != nil {
		return MutationResult{}, err
	}
	for handle, event := range events {
		if event == nil {
			return MutationResult{}, fmt.Errorf("event %s is missing or private", handle)
		}
	}
	after, err := resource.Clone(before)
	if err != nil {
		return MutationResult{}, err
	}
	if _, err := resource.SortEventReferences(after, events, options.Descending); err != nil {
		return MutationResult{}, err
	}
	plan := MutationPlan{Result: MutationResult{Kind: options.Kind, Record: before, Changes: resource.Changes(before, after)}, Steps: []Step{}, RecordStep: -1}
	if len(plan.Result.Changes) > 0 {
		plan.Steps, plan.RecordStep = []Step{{Type: options.Kind, Before: before, After: after, Ref: options.Ref}}, 0
		if options.DryRun && options.Kind == resource.People {
			if err := CheckPersonWrite(ctx, lookup, after); err != nil {
				return MutationResult{}, err
			}
		}
	}
	return runtime.ApplyMutationPlan(ctx, plan, options.DryRun)
}
