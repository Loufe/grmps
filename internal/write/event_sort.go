package write

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

// EventSort orders one person's or family's event references by date.
type EventSort struct {
	Kind       resource.Type
	Ref        string
	Descending bool
	Review
}

// SortEvents reorders the owner's complete event references in one typed
// update, as no endpoint sorts them (server gap: missing operations); primary
// birth and death indexes follow their references. A person
// sort the server would answer by selecting different vital events is refused
// by the person write guard, already in the dry run.
func (runtime Runtime) SortEvents(ctx context.Context, options EventSort) (MutationResult, error) {
	options.Required = true
	return runtime.ApplyReviewedMutation(ctx, options.Review, "record or event order changed since review", func(ctx context.Context, client *gramps.Client) (MutationPlan, string, error) {
		plan, err := planEventSort(ctx, client, options)
		if err != nil {
			return plan, "", err
		}
		hash, err := MutationReviewHash(ctx, client, plan)
		return plan, hash, err
	})
}

func planEventSort(ctx context.Context, client *gramps.Client, options EventSort) (MutationPlan, error) {
	lookup := resource.NewLookup(client)
	before, err := lookup.Find(ctx, options.Kind, options.Ref)
	if err != nil {
		return MutationPlan{}, err
	}
	refs, _, err := before.ObjectsField("event_ref_list")
	if err != nil {
		return MutationPlan{}, err
	}
	handles := make([]string, len(refs))
	for i, ref := range refs {
		handles[i] = ref.Str("ref")
	}
	events, err := resource.StoredBatch(ctx, client, resource.Events, handles, nil, nil)
	if err != nil {
		return MutationPlan{}, err
	}
	for handle, event := range events {
		if event == nil {
			return MutationPlan{}, fmt.Errorf("event %s is missing or private", handle)
		}
	}
	after, err := resource.Clone(before)
	if err != nil {
		return MutationPlan{}, err
	}
	if _, err := resource.SortEventReferences(after, events, options.Descending); err != nil {
		return MutationPlan{}, err
	}
	plan := MutationPlan{Result: MutationResult{Kind: options.Kind, Record: before, Changes: resource.Changes(before, after)}, Steps: []Step{}, RecordStep: -1}
	if len(plan.Result.Changes) > 0 {
		plan.Steps, plan.RecordStep = []Step{{Type: options.Kind, Before: before, After: after, Ref: options.Ref}}, 0
		if options.DryRun && options.Kind == resource.People {
			if err := CheckPersonWrite(ctx, lookup, after); err != nil {
				return MutationPlan{}, err
			}
		}
	}
	return plan, nil
}
