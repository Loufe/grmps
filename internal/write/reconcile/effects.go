package reconcile

import (
	"context"
	"fmt"
	"reflect"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func effectsSince(before, after []planmodel.RecordEffect) []planmodel.RecordEffect {
	previousByKey := make(map[string]planmodel.RecordEffect, len(before))
	for _, effect := range before {
		previousByKey[effect.Type.Name+"/"+effect.Handle] = effect
	}
	out := []planmodel.RecordEffect{}
	for _, effect := range after {
		if previous, found := previousByKey[effect.Type.Name+"/"+effect.Handle]; found {
			if previous.Unknown == effect.Unknown && reflect.DeepEqual(previous.After, effect.After) {
				continue
			}
			effect.Before = previous.After
		}
		out = append(out, effect)
	}
	return out
}

// reconciliationEffects records a write's native effects and carries the
// server-maintained person fields into the saved snapshots of other records.
func reconciliationEffects(plan planmodel.Reconciliation, execution write.Execution, targetType resource.Type, targetHandle string) (planmodel.Reconciliation, error) {
	plan.NativeEffects = write.MergeEffects(plan.NativeEffects, execution.Effects)
	if execution.Outcome.DiffComplete != nil && (plan.NativeDiffComplete == nil || !*execution.Outcome.DiffComplete) {
		plan.NativeDiffComplete = execution.Outcome.DiffComplete
	}
	for _, effect := range execution.Effects {
		if effect.Unknown || effect.Type == targetType && effect.Handle == targetHandle {
			continue
		}
		for i, step := range plan.Steps {
			if step.Type != effect.Type || step.After.Str("handle") != effect.Handle {
				continue
			}
			switch {
			case i < plan.Completed:
				stored, _, err := write.RebaseEffect(step.Stored, step.Stored, effect)
				if err != nil {
					return plan, err
				}
				plan.Steps[i].Stored = stored
			case step.Before != nil:
				before, after, err := write.RebaseEffect(step.Before, step.After, effect)
				if err != nil {
					return plan, err
				}
				plan.Steps[i].Before, plan.Steps[i].After = before, after
			default:
				return plan, fault.StaleReview(fmt.Errorf("native effect created or changed a pending creation %s/%s", effect.Type, effect.Handle))
			}
		}
		for i, guard := range plan.Guards {
			if guard.Type != effect.Type || guard.Record.Str("handle") != effect.Handle {
				continue
			}
			record, _, err := write.RebaseEffect(guard.Record, guard.Record, effect)
			if err != nil {
				return plan, err
			}
			plan.Guards[i].Record = record
		}
	}
	return plan, nil
}

// recoverPendingWrite resumes after an uncertain write without dispatching it
// again. The ordinary record and family paths read its target next: a target
// matching its planned state is adopted, an unchanged original (or missing
// creation) is written, and anything else is a conflict. The server side
// effects of an adopted write are unknown, so the diff is incomplete.
func recoverPendingWrite(ctx context.Context, path string, plan planmodel.Reconciliation, files planFiles) (planmodel.Reconciliation, error) {
	if _, err := pendingTargetState(plan, plan.Pending.Target); err != nil {
		return plan, err
	}
	complete := false
	plan.NativeDiffComplete = &complete
	plan.Pending = nil
	return plan, checkpointReconciliation(ctx, path, plan, files)
}

// pendingTargetState returns the planned state of the saved pending target,
// which must still be the next write of its phase.
func pendingTargetState(plan planmodel.Reconciliation, target planmodel.PendingTarget) (resource.Object, error) {
	var state resource.Object
	switch target.Phase {
	case planmodel.PendingRecords:
		if target.Index == plan.Completed && target.Index < len(plan.Steps) {
			if kind := plan.Steps[target.Index].Type; kind != (resource.Type{}) && kind == target.Type {
				state = plan.Steps[target.Index].After
			}
		}
	case planmodel.PendingFamilies:
		if target.Index == plan.FamiliesCompleted && target.Index < len(plan.Families) && target.Type == resource.Families {
			state = plan.Families[target.Index].After
		}
	}
	if state == nil || state.Str("handle") != target.Handle {
		return nil, fmt.Errorf("invalid pending %s target %d %s/%s", target.Phase, target.Index+1, target.Type, target.Handle)
	}
	return state, nil
}

func validateSavedEffect(effect planmodel.RecordEffect) error {
	if effect.Type == (resource.Type{}) {
		return fmt.Errorf("invalid native effect type %q", effect.Type)
	}
	if !write.ValidNativeHandle(effect.Handle) {
		return fmt.Errorf("invalid native effect handle for %s", effect.Type.Name)
	}
	for _, state := range []resource.Object{effect.Before, effect.After} {
		if state != nil && state.Str("handle") != effect.Handle {
			return fmt.Errorf("native effect %s/%s state identity differs", effect.Type.Name, effect.Handle)
		}
	}
	return nil
}
