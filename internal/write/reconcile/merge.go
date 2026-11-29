package reconcile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/merge"
)

// planSavedMerges reviews merges against the planned states of their
// candidates. A plan consolidates one person and one family: their merges
// share a survivor, and no merge may name a record an earlier merge removes or
// a record the plan creates.
func planSavedMerges(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, operations []planmodel.Operation, plan *planmodel.Reconciliation) error {
	if !slices.ContainsFunc(operations, func(op planmodel.Operation) bool { return op.Merge != nil }) {
		return nil
	}
	effects, err := newPlannedMergeEffects(ctx, lookup, *plan)
	if err != nil {
		return err
	}
	removed, survivors := map[string]bool{}, map[string]string{}
	for i, op := range operations {
		if op.Merge == nil {
			continue
		}
		kind, _ := resource.Find(op.Type)
		for _, ref := range []string{op.Merge.Survivor, op.Merge.Other} {
			record, err := lookup.Find(ctx, kind, ref)
			if err != nil {
				return fmt.Errorf("operation %d: %w", i+1, err)
			}
			key := kind.Name + "/" + record.Str("handle")
			if removed[key] {
				return fmt.Errorf("operation %d: %s %s is removed by an earlier merge", i+1, kind.Singular, ref)
			}
			if j := plan.StepIndex(kind, record.Str("handle")); j >= 0 && plan.Steps[j].Before == nil {
				return fmt.Errorf("operation %d: merges need existing records; %s %s is created by this plan", i+1, kind.Singular, ref)
			}
		}
		review, err := merge.PrepareWith(ctx, client, lookup, plan.Server, plan.Tree, kind, op.Merge.Survivor, op.Merge.Other)
		if err != nil {
			return fmt.Errorf("operation %d: %w", i+1, err)
		}
		if err := review.ValidateDiscard(op.Merge.AcceptDiscard); err != nil {
			return fmt.Errorf("operation %d: %w", i+1, err)
		}
		survivor, other := review.Survivor.Str("handle"), review.Other.Str("handle")
		if kind == resource.People || kind == resource.Families {
			if previous, exists := survivors[kind.Name]; exists && previous != survivor {
				return fmt.Errorf("operation %d: consolidate one %s per plan; an earlier merge keeps %s %s", i+1, kind.Singular, kind.Singular, previous)
			}
			survivors[kind.Name] = survivor
		}
		changes, err := effects.merge(ctx, lookup, kind, review)
		if err != nil {
			return fmt.Errorf("operation %d: %w", i+1, err)
		}
		removed[kind.Name+"/"+other] = true
		plan.Merges = append(plan.Merges, planmodel.SavedMerge{Type: kind, Survivor: survivor, SurvivorID: review.Survivor.Str("gramps_id"), Other: other, OtherID: review.Other.Str("gramps_id"), Accepted: slices.Clone(review.Discarded), RecordChanges: changes})
	}
	return nil
}

// plannedMergeEffects counts the records each saved merge commits when it
// runs, after every record, family and earlier merge in the plan: planned
// records and family memberships may newly reference the removed record, and
// records that referenced a record an earlier merge removed into it then
// reference it. A record removed by an earlier merge is counted as its
// survivor.
type plannedMergeEffects struct {
	records  map[string]resource.Reference
	states   map[string]resource.Object                // planned states, including family membership side effects
	absorbed map[resource.Reference][]string           // survivor -> handles earlier merges removed into it
	removed  map[resource.Reference]resource.Reference // removed record -> its survivor
}

func newPlannedMergeEffects(ctx context.Context, lookup *resource.Lookup, plan planmodel.Reconciliation) (*plannedMergeEffects, error) {
	effects := &plannedMergeEffects{records: map[string]resource.Reference{}, states: map[string]resource.Object{}, absorbed: map[resource.Reference][]string{}, removed: map[resource.Reference]resource.Reference{}}
	people := resource.People
	for _, step := range plan.Steps {
		kind := step.Type
		record, err := lookup.ByHandle(ctx, kind, step.After.Str("handle"))
		if err != nil {
			return nil, err
		}
		effects.plan(kind, record)
	}
	for _, family := range plan.Families {
		effects.plan(resource.Families, family.After)
		seen := map[string]bool{}
		for _, person := range family.People {
			if seen[person.Handle] {
				continue
			}
			seen[person.Handle] = true
			base := effects.states["people/"+person.Handle]
			if base == nil {
				var err error
				if base, err = lookup.ByHandle(ctx, people, person.Handle); err != nil {
					return nil, err
				}
			}
			expected, err := familyExpected(base, family)
			if err != nil {
				return nil, err
			}
			effects.plan(people, expected)
		}
	}
	return effects, nil
}

func (effects *plannedMergeEffects) plan(kind resource.Type, record resource.Object) {
	key := kind.Name + "/" + record.Str("handle")
	effects.records[key] = resource.Reference{Type: kind, Handle: record.Str("handle")}
	effects.states[key] = record
}

func (effects *plannedMergeEffects) resolve(ref resource.Reference) resource.Reference {
	for effects.removed[ref].Handle != "" {
		ref = effects.removed[ref]
	}
	return ref
}

// merge counts the records the merge commits (merge.Committed) from the
// records then referencing the removed record or one an earlier merge removed
// into it, then records the merge for later counts.
func (effects *plannedMergeEffects) merge(ctx context.Context, lookup *resource.Lookup, kind resource.Type, review planmodel.MergePlan) (int, error) {
	survivor, other := resource.Reference{Type: kind, Handle: review.Survivor.Str("handle")}, resource.Reference{Type: kind, Handle: review.Other.Str("handle")}
	removed := append([]string{other.Handle}, effects.absorbed[other]...)
	candidates := maps.Clone(effects.records)
	for _, entry := range review.Incoming {
		key := entry.Type.Name + "/" + entry.Record.Str("handle")
		if _, exists := candidates[key]; !exists {
			candidates[key] = resource.Reference{Type: entry.Type, Handle: entry.Record.Str("handle")}
		}
	}
	read := []resource.Reference{}
	for _, handle := range removed[1:] {
		refs, err := lookup.Incoming(ctx, kind, handle)
		if err != nil {
			return 0, err
		}
		for _, ref := range refs {
			if key := ref.Type.Name + "/" + ref.Handle; candidates[key].Handle == "" {
				candidates[key] = ref
				read = append(read, ref)
			}
		}
	}
	if err := lookup.BatchReferences(ctx, read); err != nil {
		return 0, err
	}
	backlinks := []resource.Reference{}
	for _, key := range slices.Sorted(maps.Keys(candidates)) {
		record := effects.states[key]
		if record == nil {
			var err error
			if record, err = lookup.ByHandle(ctx, candidates[key].Type, candidates[key].Handle); err != nil {
				return 0, err
			}
		}
		if slices.ContainsFunc(removed, func(handle string) bool { return len(resource.ReferenceLocations(record, kind, handle)) > 0 }) {
			backlinks = append(backlinks, candidates[key])
		}
	}
	committed := merge.Committed(review, backlinks, effects.resolve)
	effects.absorbed[survivor] = append(effects.absorbed[survivor], removed...)
	effects.removed[other] = survivor
	return planmodel.MergeRecordChanges(len(committed)), nil
}

func validateSavedMerges(plan planmodel.Reconciliation) error {
	if plan.MergesCompleted < 0 || plan.MergesCompleted > len(plan.Merges) {
		return errors.New("invalid merge progress")
	}
	for i, saved := range plan.Merges {
		if merge.Lists[saved.Type] == nil || saved.Survivor == "" || saved.Other == "" || saved.Survivor == saved.Other || saved.RecordChanges < 2 {
			return errors.New("invalid planned merge")
		}
		if pending := saved.Pending; pending != nil && (i != plan.MergesCompleted || pending.Type != saved.Type || pending.Survivor.Str("handle") != saved.Survivor || pending.Other.Str("handle") != saved.Other) {
			return errors.New("invalid pending merge")
		}
		if i < plan.MergesCompleted && saved.Outcome == nil {
			return errors.New("completed merge has no outcome")
		}
	}
	return nil
}

// applyMerges runs the remaining merges once every other phase is complete.
// A saved intent may represent an in-flight request while both records exist.
func applyMerges(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, files planFiles) (planmodel.Reconciliation, error) {
	if plan.MergesCompleted < len(plan.Merges) && (plan.Completed < len(plan.Steps) || plan.FamiliesCompleted < len(plan.Families)) {
		return plan, errors.New("merges wait for every record and family write; resume apply with the same plan file " + path)
	}
	for i := plan.MergesCompleted; i < len(plan.Merges); i++ {
		saved := plan.Merges[i]
		kind := saved.Type
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "merges", Current: i + 1, Total: len(plan.Merges), Message: fmt.Sprintf("Merge %d/%d: %s %s into %s", i+1, len(plan.Merges), kind.Singular, saved.OtherID, saved.SurvivorID)})
		result, err := applySavedMerge(ctx, w, path, plan, files, i)
		if err != nil {
			return plan, fmt.Errorf("reconciliation merge %d of %d failed: %w", i+1, len(plan.Merges), err)
		}
		plan.Merges[i].Pending, plan.Merges[i].Outcome, plan.Merges[i].Diff = nil, &result.Outcome, result.Diff
		plan.MergesCompleted = i + 1
		if err := checkpointReconciliation(ctx, path, plan, files); err != nil {
			return plan, fmt.Errorf("merge %d verified but progress save failed: %w; resume the same plan", i+1, err)
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "merges", Current: i + 1, Total: len(plan.Merges), Final: i+1 == len(plan.Merges), Message: fmt.Sprintf("Merge %d/%d verified and saved", i+1, len(plan.Merges))})
	}
	return plan, nil
}

// applySavedMerge either recovers an earlier intent or saves and sends a fresh
// one. The native endpoint returns no operation receipt (api/resources/merge.py:135,
// 172, 208), so an uncertain dispatch keeps the saved review for readback.
func applySavedMerge(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, files planFiles, i int) (write.Result, error) {
	client, saved := w.client(), &plan.Merges[i]
	if saved.Pending != nil {
		result, err := merge.Recover(ctx, client, *saved.Pending)
		return result, fault.PendingMutation(err)
	}
	review, err := merge.PrepareSaved(ctx, client, *saved)
	if err != nil {
		return write.Result{}, fmt.Errorf("%w; no merge sent", err)
	}
	saved.Pending = &review
	var result write.Result
	if err = saveReconciliation(ctx, path, plan, files); err != nil {
		// Publication may have succeeded before the save returned an error.
		err = fmt.Errorf("cannot save merge intent; no merge sent: %w", err)
	} else {
		result, err = merge.SendSaved(ctx, w.session, w.change, *saved)
		if outcome := write.FailureOutcome(err).Outcome; err == nil || outcome != "" && outcome != planmodel.Unchanged {
			return result, err
		}
	}
	saved.Pending = nil
	if saveErr := checkpointReconciliation(ctx, path, plan, files); saveErr != nil {
		saved.Pending = &review
		err = errors.Join(err, fmt.Errorf("clear rejected or unsent merge intent: %w", saveErr))
	}
	return result, err
}

// checkMerges inspects merges without writes. Remaining merges are reviewed
// from live records only once every other phase is complete; until then their
// candidates are guarded like any other read. Conflicts are returned apart
// from a failure to check.
func checkMerges(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation) ([]CheckEntry, []error, error) {
	checks := []CheckEntry{}
	ready := plan.Completed == len(plan.Steps) && plan.FamiliesCompleted == len(plan.Families)
	var conflicts []error
	for i, saved := range plan.Merges {
		kind := saved.Type
		check := CheckEntry{Merge: i + 1, RecordRef: resource.RecordRef{Type: kind.Singular, Handle: saved.Other, GrampsID: saved.OtherID}, Into: &resource.RecordRef{Type: kind.Singular, Handle: saved.Survivor, GrampsID: saved.SurvivorID}, State: "waiting"}
		if saved.Pending != nil {
			if err := checkPendingMerge(ctx, client, *saved.Pending, &check); err != nil {
				conflicts = append(conflicts, fault.PendingMutation(fmt.Errorf("merge %d could not be verified: %w", i+1, err)))
			}
		} else if i < plan.MergesCompleted || ready {
			_, survivorErr := resource.Stored(ctx, client, kind, saved.Survivor)
			_, otherErr := resource.Stored(ctx, client, kind, saved.Other)
			for _, err := range []error{survivorErr, otherErr} {
				if err != nil && !resource.IsNotFound(err) {
					return checks, conflicts, err
				}
			}
			var conflict error
			switch {
			case survivorErr != nil:
				conflict = fmt.Errorf("merge %d survivor %s is missing", i+1, saved.SurvivorID)
			case i < plan.MergesCompleted && otherErr == nil:
				conflict = fmt.Errorf("completed merge %d other record %s exists", i+1, saved.OtherID)
			case i < plan.MergesCompleted:
				check.State = "completed"
			case otherErr != nil:
				conflict = fmt.Errorf("merge %d other record %s is missing", i+1, saved.OtherID)
			default:
				_, err := merge.PrepareSaved(ctx, client, saved)
				var domain *fault.Error
				if err != nil && (!errors.As(err, &domain) || domain.Code != fault.StaleReviewCode) {
					return checks, conflicts, err
				}
				conflict = err
				check.State = "ready"
			}
			if conflict != nil {
				check.conflict(conflict)
				conflicts = append(conflicts, conflict)
			}
		}
		checks = append(checks, check)
	}
	return checks, conflicts, nil
}

// checkPendingMerge reports the readback without emitting a write receipt.
func checkPendingMerge(ctx context.Context, client *gramps.Client, pending planmodel.MergePlan, check *CheckEntry) error {
	result, err := merge.Recover(ctx, client, pending)
	if err == nil {
		check.State = "applied"
		return nil
	}
	var failure *write.OutcomeError
	if errors.As(err, &failure) {
		err = failure.Err
	}
	check.State, check.Message, check.Recovery = "uncertain", err.Error(), result.Outcome.Recovery
	return err
}
