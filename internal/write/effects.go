package write

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// trustMutation records the transaction a typed write returned as the stored
// result of step. Records holds the target's stored native state.
func trustMutation(step Step, body []byte) (Execution, error) {
	effects, err := TransactionEffects(body)
	if err != nil {
		return Execution{}, err
	}
	result := Execution{}
	handle := step.After.Str("handle")
	for _, effect := range effects {
		if effect.Type == step.Type && effect.Handle == handle {
			if effect.After == nil || (effect.Before == nil) != (step.Before == nil) {
				return Execution{}, fmt.Errorf("native transaction does not record the %s of %s/%s", step.action(), step.Type.Name, handle)
			}
			result.Records = []resource.Object{effect.After}
		}
	}
	result.Effects = effects
	if result.Records == nil {
		return Execution{}, fmt.Errorf("native transaction does not include %s/%s", step.Type.Name, handle)
	}
	complete := true
	result.Outcome, result.Diff = EffectResults(result.Effects)
	result.Outcome.DiffComplete = &complete
	return result, nil
}

// ResolveLost applies the one rule for a write whose response was lost or
// unusable. An interrupted command does not read. Otherwise state reads the
// target fresh, under a context that outlives an interrupt, and reports
// whether it holds the original state or the intended result; its error is a
// failed read or a conflict it can name. The intended result is stored (nil),
// and every other observation stays uncertain, shaped by unknown. The
// original state may still be visible while the request is in progress.
// Every failure wraps only cause, the write's own error.
func ResolveLost(ctx context.Context, cause error, unknown func(error) error, state func(context.Context) (original, intended bool, err error)) error {
	if ctx.Err() != nil {
		return unknown(fmt.Errorf("%w; the command was interrupted before the write was resolved", cause))
	}
	ctx, cancel := VerificationContext(ctx)
	defer cancel()
	switch original, intended, err := state(ctx); {
	case err != nil:
		return unknown(fmt.Errorf("%w; resolving the write failed: %s", cause, err.Error()))
	case original:
		return unknown(fmt.Errorf("%w; the original state is still visible but the write may still commit", cause))
	case intended:
		return nil
	default:
		return unknown(fmt.Errorf("%w; its current state matches neither the original nor the intended result", cause))
	}
}

// resolveLostWrite resolves a creation or update by reading its record. A
// stored write's server side effects are unknown, so its diff is incomplete.
func resolveLostWrite(ctx context.Context, client *gramps.Client, step Step, cause error) (Execution, error) {
	handle := step.After.Str("handle")
	cause = fmt.Errorf("%s %s/%s: %w", step.action(), step.Type.Name, handle, cause)
	unknown := func(err error) error {
		return uncertain(fmt.Errorf("%w; inspect with %s and history list before retrying", err, output.Command(step.Type.Name+" get", nil, handle)), step.After)
	}
	var current resource.Object
	err := ResolveLost(ctx, cause, unknown, func(ctx context.Context) (bool, bool, error) {
		var err error
		current, err = resource.Stored(ctx, client, step.Type, handle)
		if step.Before == nil && resource.IsNotFound(err) {
			return true, false, nil
		}
		if err != nil {
			return false, false, err
		}
		if step.Before != nil && checkUnchanged(step.Type, step.Before, current) == nil {
			return true, false, nil
		}
		intended, err := intendedFields(step)
		return false, err == nil && MatchesPlanned(intended, current), err
	})
	if err != nil {
		return Execution{}, err
	}
	result := Execution{Records: []resource.Object{current}, Effects: []planmodel.RecordEffect{{Type: step.Type, Handle: handle, Before: step.Before, After: current}}}
	complete := false
	result.Outcome, result.Diff = EffectResults(result.Effects)
	result.Outcome.DiffComplete = &complete
	return result, nil
}

// intendedFields are the planned fields a stored write must show: a whole
// creation, or the values an update changed, allowing server defaults
// elsewhere.
func intendedFields(step Step) (resource.Object, error) {
	after, err := resource.Clone(step.After)
	if err != nil || step.Before == nil {
		return after, err
	}
	before, err := resource.Clone(step.Before)
	if err != nil {
		return nil, err
	}
	intended := changedValues(before, after)
	intended["handle"] = after["handle"]
	return intended, nil
}

// EffectResults reports the outcome and diff of each effect. Unknown effects
// are uncertain; their diff shows the planned change.
func EffectResults(effects []planmodel.RecordEffect) (planmodel.Outcome, []planmodel.RecordDiff) {
	receipts := make([]planmodel.Outcome, 0, len(effects))
	diffs := []planmodel.RecordDiff{}
	for _, effect := range effects {
		kind := effect.Type
		state := effect.After
		if state == nil {
			state = effect.Before
		}
		receipt := planmodel.Record{Type: kind.Singular, Handle: effect.Handle, GrampsID: state.Str("gramps_id"), Outcome: planmodel.Uncertain}
		changes := resource.Changes(effect.Before, effect.After)
		if !effect.Unknown {
			switch {
			case effect.After == nil && effect.Before == nil:
				receipt.Outcome, receipt.Verified = planmodel.Unchanged, true
			case effect.After == nil:
				receipt.Outcome, receipt.Verified = planmodel.Deleted, true
			default:
				receipt = Receipt(Step{Type: kind, Before: effect.Before, After: effect.After}, effect.After, true)
				if effect.Before != nil && len(changes) == 0 {
					receipt.Outcome = planmodel.Unchanged
				}
			}
		}
		if len(changes) > 0 {
			diff := Diff(kind, effect.Before, effect.After)
			diff.Uncertain = effect.Unknown
			diffs = append(diffs, diff)
		}
		receipts = append(receipts, planmodel.Single(receipt))
	}
	return Unchanged().Add(receipts...), diffs
}

// MergeEffects folds later effects into earlier ones, keeping each record's
// first before state and taking the latest state and certainty.
func MergeEffects(first, next []planmodel.RecordEffect) []planmodel.RecordEffect {
	indexes := make(effectIndex, len(first)+len(next))
	for i, effect := range first {
		indexes[effect.Type.Name+"/"+effect.Handle] = i
	}
	for _, effect := range next {
		first = indexes.add(first, effect)
	}
	return first
}

type effectIndex map[string]int

// add preserves first-seen order and the original state across native
// transaction rows, individual write steps and saved checkpoints.
func (indexes effectIndex) add(effects []planmodel.RecordEffect, effect planmodel.RecordEffect) []planmodel.RecordEffect {
	key := effect.Type.Name + "/" + effect.Handle
	if i, found := indexes[key]; found {
		effect.Before = effects[i].Before
		effects[i] = effect
		return effects
	}
	indexes[key] = len(effects)
	return append(effects, effect)
}

// Projected returns planned, the rendered record a write sent, updated with
// the stored values whose native form matches the rendered one: top-level
// scalars, such as the ID, change stamp and vital-event indexes, and handle
// lists, such as a person's family links. Typed values and nested objects
// keep their planned rendered form. Like a read, it has no class marker.
func Projected(planned, stored resource.Object) resource.Object {
	projected, err := resource.Clone(planned)
	if err != nil {
		return planned
	}
	delete(projected, "_class")
	for key, value := range stored {
		if key != "_class" && sameForm(value) {
			projected[key] = value
		}
	}
	return projected
}

func sameForm(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		return false
	case []any:
		for _, item := range value {
			if _, ok := item.(string); !ok {
				return false
			}
		}
		return true
	default:
		return true
	}
}

// Rendered reads the rendered form of a record a write just stored, for
// callers that keep or edit rendered snapshots: the server returns native
// states, and GET's rendered form (pinned gramps-web-api api/resources/emit.py:48-102)
// cannot be derived from them without the server's type tables. Like the
// write it follows, the read completes when the caller is interrupted. A
// different change stamp means the record changed after that write.
func Rendered(ctx context.Context, client *gramps.Client, kind resource.Type, stored resource.Object) (resource.Object, error) {
	ctx, cancel := VerificationContext(ctx)
	defer cancel()
	handle := stored.Str("handle")
	current, err := resource.Stored(ctx, client, kind, handle)
	if err != nil {
		return nil, err
	}
	if current.Str("change") != stored.Str("change") {
		return nil, fault.StaleReview(fmt.Errorf("%s %s changed after it was written", kind.Singular, handle))
	}
	return current, nil
}
