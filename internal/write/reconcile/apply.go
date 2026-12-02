package reconcile

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

// writer is the session a saved plan applies under and the Change that counts
// every send of the plan (uploads, record batches and steps, families and
// merges) within the work it declared.
type writer struct {
	session *write.Session
	change  write.Change
}

func (w writer) client() *gramps.Client { return w.session.Client() }

// applySavedReconciliation runs guarded writes in order from plan, saved at
// path. Callers hold the shared write lock before loading plan and until this
// returns, so a queued writer never resumes from stale progress; options are
// already validated. The outcome describes only this invocation, including
// partial/uncertain writes.
func applySavedReconciliation(ctx context.Context, s *write.Session, path string, plan planmodel.Reconciliation, options ApplyOptions) (planmodel.Reconciliation, planmodel.Outcome, error) {
	path, err := canonicalReconciliationPath(path)
	if err != nil {
		return plan, planmodel.Outcome{}, err
	}
	limits := plan.Limits.Tighten(options.Limits)
	if err := checkCurrentPlanLimits(ctx, s.Client(), limits, plan); err != nil {
		plan.Limits = limits
		return plan, planmodel.Outcome{}, err
	}
	// Apply passes the session's limits as options.Limits; the tightened limits
	// never exceed them, so this refuses nothing Check accepted.
	change, err := s.Declare(plan.Work().RecordChanges)
	if err != nil {
		return plan, planmodel.Outcome{}, err
	}
	files := options.files
	files.stagingDirectory, files.body = options.StagingDirectory, &encodedBody{}
	if limits != plan.Limits {
		plan.Limits = limits
		if err := saveReconciliation(ctx, path, plan, files); err != nil {
			return plan, planmodel.Outcome{}, err
		}
	}
	initial := invocationStart{records: plan.Completed, families: plan.FamiliesCompleted, merges: plan.MergesCompleted, effects: slices.Clone(plan.NativeEffects), uploads: slices.Clone(plan.Uploads)}
	plan, err = applyReconciliation(ctx, writer{s, change}, path, plan, options.BatchSize, files)
	return plan, initial.outcome(plan, path, err), err
}

// checkReconciliationBinding confirms that client targets the plan's server and tree.
func checkReconciliationBinding(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation) error {
	server, tree, err := endpoint.Binding(ctx, client)
	if err != nil {
		return err
	}
	if server != plan.Server || tree != plan.Tree {
		return errors.New("plan belongs to a different server or tree")
	}
	return nil
}

func applyReconciliation(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, batchSize int, files planFiles) (planmodel.Reconciliation, error) {
	if err := checkReconciliationBinding(ctx, w.client(), plan); err != nil {
		return plan, err
	}
	// Merges consolidate records written by earlier phases; once they begin,
	// those phases are history and each merge is reviewed from live records.
	if plan.MergesStarted() {
		return applyMerges(ctx, w, path, plan, files)
	}
	plan, err := preflightReconciliation(ctx, w, path, plan, files)
	if err != nil {
		return plan, err
	}
	plan, familyReadyAfter, err := orderPendingSteps(ctx, path, plan, batchSize, files)
	if err != nil {
		return plan, err
	}
	plan, err = applyFamilies(ctx, w, path, plan, familyReadyAfter, files)
	if err != nil {
		return plan, err
	}
	for i := plan.Completed; i < len(plan.Steps); i = plan.Completed {
		if batchSize > 1 && batchableCreate(plan.Steps[i]) {
			plan, err = applyRecordBatch(ctx, w, path, plan, i, reconciliationBatchEnd(plan, i, batchSize, familyReadyAfter), files)
		} else {
			plan, err = applyRecordStep(ctx, w, path, plan, i, files)
		}
		if err != nil {
			return plan, err
		}
		plan, err = applyFamilies(ctx, w, path, plan, familyReadyAfter, files)
		if err != nil {
			return plan, err
		}
	}
	return applyMerges(ctx, w, path, plan, files)
}

// preflightReconciliation recovers pending native effects, checks the plan
// against live records and uploads its originals before any record write.
func preflightReconciliation(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, files planFiles) (planmodel.Reconciliation, error) {
	client := w.client()
	var err error
	if plan.Pending != nil {
		plan, err = recoverPendingWrite(ctx, path, plan, files)
		if err != nil {
			return plan, err
		}
	}
	if _, conflicts, err := checkReconciliation(ctx, client, plan, false); err != nil || len(conflicts) > 0 {
		return plan, errors.Join(append(conflicts, err)...)
	}
	if plan.Limits.MaxRecordChanges > 0 {
		if err := checkEventRecordChanges(ctx, client, plan); err != nil {
			return plan, err
		}
	}
	plan, err = applyUploads(ctx, w, path, plan, files)
	if err != nil {
		return plan, err
	}
	plan, _, err = familyState(ctx, client, plan)
	if err != nil {
		return plan, err
	}
	_, conflicts, err := checkReconciliationGuards(ctx, client, plan.Guards)
	return plan, errors.Join(append(conflicts, err)...)
}

// orderPendingSteps moves independent notes and the prerequisites of ready
// families ahead, saving a changed order, and returns the step count after
// which each family is ready.
func orderPendingSteps(ctx context.Context, path string, plan planmodel.Reconciliation, batchSize int, files planFiles) (planmodel.Reconciliation, []int, error) {
	if batchSize > 1 {
		var notes int
		plan, notes = orderIndependentNotes(plan)
		if notes > 0 {
			if err := saveReconciliation(ctx, path, plan, files); err != nil {
				return plan, nil, fmt.Errorf("cannot save pending note order: %w", err)
			}
			observe.Emit(ctx, observe.Event{Kind: "progress", Message: fmt.Sprintf("Ordered %d independent pending notes first; retained %d completed steps", notes, plan.Completed)})
		}
	}
	plan, familyReadyAfter, orderChanged, err := orderReadyFamilies(plan)
	if err != nil {
		return plan, nil, err
	}
	if orderChanged {
		if err := saveReconciliation(ctx, path, plan, files); err != nil {
			return plan, nil, fmt.Errorf("cannot save pending family order: %w", err)
		}
	}
	return plan, familyReadyAfter, nil
}

// applyRecordBatch creates steps start to end in one native batch and saves
// their progress.
func applyRecordBatch(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, start, end int, files planFiles) (planmodel.Reconciliation, error) {
	observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "records", Current: end, Total: len(plan.Steps), Message: fmt.Sprintf("Reconciliation %d-%d/%d: create record batch", start+1, end, len(plan.Steps))})
	stored, err := createSavedBatch(ctx, w, plan.Steps[start:end])
	if err != nil {
		return plan, fmt.Errorf("reconciliation batch %d-%d failed: %w; resume apply with the same plan file %s", start+1, end, err, path)
	}
	for j, record := range stored {
		recordCompleted(&plan, start+j, record)
	}
	if err := checkpointReconciliation(ctx, path, plan, files); err != nil {
		return plan, fmt.Errorf("batch %d-%d stored but progress save failed: %w; resume the same plan", start+1, end, err)
	}
	observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "records", Current: end, Total: len(plan.Steps), Final: end == len(plan.Steps), Message: fmt.Sprintf("Reconciliation %d/%d stored and saved", end, len(plan.Steps))})
	return plan, nil
}

// applyRecordStep writes step i with its native effects and saves its
// progress with the record's rendered snapshot. An uncertain write, or one
// whose snapshot could not be read, is saved for recovery on resume.
func applyRecordStep(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, i int, files planFiles) (planmodel.Reconciliation, error) {
	step := plan.Steps[i]
	kind := step.Type
	handle := step.After.Str("handle")
	observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "records", Current: i + 1, Total: len(plan.Steps), Message: fmt.Sprintf("Reconciliation %d/%d: %s", i+1, len(plan.Steps), kind.Singular)})
	result, recovered, err := executeSavedRecord(ctx, w, plan, step, func(adjusted planmodel.SavedStep) error {
		plan.Steps[i] = adjusted
		return saveReconciliation(ctx, path, plan, files)
	})
	var stored resource.Object
	if recovered {
		// An adopted write has no response diff, so the native diff is
		// incomplete unless an earlier receipt recorded the target's effect.
		stored = result.Records[0]
		if !slices.ContainsFunc(plan.NativeEffects, func(effect planmodel.RecordEffect) bool {
			return effect.Type == kind && effect.Handle == handle && !effect.Unknown
		}) {
			complete := false
			plan.NativeDiffComplete = &complete
		}
	} else if plan, stored, err = renderedWrite(ctx, w.client(), path, plan, result, err, planmodel.PendingTarget{Phase: planmodel.PendingRecords, Index: i, Type: kind, Handle: handle}, files); err != nil {
		return plan, fmt.Errorf("reconciliation step %d of %d failed: %w; resume apply with the same plan file %s", i+1, len(plan.Steps), err, path)
	}
	recordCompleted(&plan, i, stored)
	if err := checkpointReconciliation(ctx, path, plan, files); err != nil {
		return plan, fmt.Errorf("step %d stored but progress save failed: %w; resume the same plan to inspect the planned state", i+1, err)
	}
	observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "records", Current: i + 1, Total: len(plan.Steps), Final: i+1 == len(plan.Steps), Message: fmt.Sprintf("Reconciliation %d/%d stored and saved", i+1, len(plan.Steps))})
	return plan, nil
}

// renderedWrite settles a dispatched record or family write: it folds the
// write's native effects into the plan and reads the rendered snapshot that
// later reconcile and import comparisons use. On failure it saves the plan,
// with the target as its pending write when the outcome is uncertain,
// including a stored write whose snapshot could not be read.
func renderedWrite(ctx context.Context, client *gramps.Client, path string, plan planmodel.Reconciliation, execution write.Execution, err error, target planmodel.PendingTarget, files planFiles) (planmodel.Reconciliation, resource.Object, error) {
	plan, rebaseErr := reconciliationEffects(plan, execution, target.Type, target.Handle)
	pending := write.FailureOutcome(err)
	if err == nil {
		err = rebaseErr
	}
	if err == nil {
		stored, readErr := write.Rendered(ctx, client, target.Type, execution.Records[0])
		if readErr == nil {
			return plan, stored, nil
		}
		err, pending = fmt.Errorf("the write was stored but reading its record failed: %w", readErr), execution.Outcome
		pending.Outcome = planmodel.Uncertain
	}
	if pending.Outcome == planmodel.Uncertain {
		plan.Pending = &planmodel.PendingWrite{Target: target, Outcome: pending}
	}
	if saveErr := checkpointReconciliation(ctx, path, plan, files); saveErr != nil {
		err = errors.Join(err, fmt.Errorf("save native effects: %w", saveErr))
	}
	return plan, nil, err
}

func recordCompleted(plan *planmodel.Reconciliation, index int, stored resource.Object) {
	plan.Steps[index].Stored = stored
	kind := plan.Steps[index].Type
	for key, result := range plan.Results {
		if result.Type == kind.Singular && result.Handle == stored.Str("handle") {
			result.GrampsID = stored.Str("gramps_id")
			plan.Results[key] = result
		}
	}
	plan.Completed = index + 1
}

// applyLocked runs plan, loaded from path after s acquired the write lock,
// through one live mutation scope. Run validates options first.
func applyLocked(ctx context.Context, s *write.Session, path string, plan planmodel.Reconciliation, options ApplyOptions) (planmodel.Reconciliation, planmodel.Outcome, error) {
	if err := s.Active(); err != nil {
		return plan, planmodel.Outcome{}, err
	}
	return applySavedReconciliation(ctx, s, path, plan, options)
}

// invocationStart separates receipts from earlier invocations from effects and
// completed phases produced by this apply call.
type invocationStart struct {
	records, families, merges int
	effects                   []planmodel.RecordEffect
	uploads                   []planmodel.SavedUpload
}

func (initial invocationStart) outcome(plan planmodel.Reconciliation, path string, err error) planmodel.Outcome {
	steps, stored := []write.Step{}, []resource.Object{}
	for _, step := range plan.Steps[initial.records:plan.Completed] {
		steps = append(steps, write.Step{Type: step.Type, Before: step.Before, After: step.After})
		stored = append(stored, step.Stored)
	}
	invocationEffects := effectsSince(initial.effects, plan.NativeEffects)
	effectOutcome, _ := write.EffectResults(invocationEffects)
	parts := []planmodel.Outcome{effectOutcome}
	native := make(map[[2]string]bool, len(invocationEffects))
	for _, effect := range invocationEffects {
		native[[2]string{effect.Type.Name, effect.Handle}] = true
	}
	for i, step := range steps {
		if !native[[2]string{step.Type.Name, step.After.Str("handle")}] {
			parts = append(parts, write.Written(step, stored[i]))
		}
	}
	for _, family := range plan.Families[initial.families:plan.FamiliesCompleted] {
		if !native[[2]string{resource.Families.Name, family.After.Str("handle")}] {
			parts = append(parts, write.Written(write.Step{Type: resource.Families, Before: family.Before, After: family.After}, family.Stored))
		}
	}
	parts = append(parts, uploadResults(initial.uploads, plan.Uploads))
	for _, saved := range plan.Merges[initial.merges:plan.MergesCompleted] {
		parts = append(parts, *saved.Outcome)
	}
	var execution *write.OutcomeError
	if errors.As(err, &execution) {
		parts = append(parts, execution.Result)
	}
	// Effects and receipts carry no diff completeness, so the saved native
	// diff's is the value later parts may lower.
	outcome := write.Unchanged()
	outcome.DiffComplete = plan.NativeDiffComplete
	outcome = outcome.Add(parts...)
	if err != nil {
		outcome = outcome.Failed()
		resume := "Resume with " + output.Command("reconcile apply", nil, path)
		if plan.MergesCompleted < len(plan.Merges) && plan.Merges[plan.MergesCompleted].Pending != nil {
			outcome.Recovery = append(outcome.Recovery, resume+" to verify the pending merge")
		} else {
			outcome.Recovery = []string{resume}
		}
	}
	return outcome
}
