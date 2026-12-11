package write

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

// MutationRunner runs a prepared mutation against a write runtime.
type MutationRunner = func(context.Context, Runtime) (MutationResult, error)

func (runtime Runtime) Mutate(ctx context.Context, mutation PreparedMutation) (MutationResult, error) {
	plan, err := mutation.Plan(ctx, resource.NewLookup(runtime.Client()))
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, mutation.dryRun)
}

// MutatePrepared shares lookup, owned records, previews, no-op detection,
// locking and verified writes. Typed adapters may edit retained stored objects
// directly, without passing unknown server fields through input validation.
func (runtime Runtime) MutatePrepared(ctx context.Context, options MutationInput, prepare func(context.Context, *resource.Lookup, resource.Object) (resource.Object, error)) (MutationResult, error) {
	plan, err := PlanPrepared(ctx, resource.NewLookup(runtime.Client()), options, prepare)
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, options.DryRun)
}

func (runtime Runtime) ApplyMutationPlan(ctx context.Context, plan MutationPlan, dryRun bool) (MutationResult, error) {
	result := plan.Result
	if dryRun {
		var err error
		result.Preview, err = PreviewPlanned(plan.Steps, nil, "")
		return result, err
	}
	execution, err := runtime.Execute(ctx, plan.Steps)
	if err != nil {
		return MutationResult{}, err
	}
	return plan.Complete(execution), nil
}

// ApplyReviewedMutation previews a hashed mutation plan, or prepares it once
// under the write lock and executes it when its hash matches the review.
func (runtime Runtime) ApplyReviewedMutation(ctx context.Context, review Review, stale string, prepare func(context.Context, *gramps.Client) (MutationPlan, string, error)) (MutationResult, error) {
	return ReviewFlow[MutationPlan, MutationResult]{
		Prepare: prepare,
		Stale:   stale,
		Preview: func(plan MutationPlan, hash string) (MutationResult, error) {
			preview, err := PreviewPlanned(plan.Steps, plan.Result.Record, hash)
			return MutationResult{Preview: preview}, err
		},
		Send: func(ctx context.Context, session *Session, plan MutationPlan) (MutationResult, error) {
			execution, err := session.Execute(ctx, plan.Steps)
			if err != nil {
				return MutationResult{}, err
			}
			return plan.Complete(execution), nil
		},
	}.Run(ctx, runtime, review)
}

// MutationReviewHash binds a review to the native tree and complete record
// snapshots. Resource types contain callbacks and must not be serialized.
// Created records are named as PreviewPlanned names them, so preparing the same
// plan again yields the same hash.
func MutationReviewHash(ctx context.Context, client *gramps.Client, plan MutationPlan) (string, error) {
	server, tree, err := endpoint.Binding(ctx, client)
	if err != nil {
		return "", err
	}
	named, record, err := nameCreated(plan.Steps, plan.Result.Record)
	if err != nil {
		return "", err
	}
	steps := make([]resource.Object, 0, len(named))
	for _, step := range named {
		steps = append(steps, resource.Object{"type": step.Type.Name, "before": step.Before, "after": step.After})
	}
	return planmodel.Hash(resource.Object{"server": server, "tree": tree, "record": record, "steps": steps})
}
