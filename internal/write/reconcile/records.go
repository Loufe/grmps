package reconcile

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// A lost response or progress save is recovered from the original planned
// handles. Only missing records are sent, in dependency order; every present
// record must match. Reads are grouped by type, writes retain their ordering.
func createSavedBatch(ctx context.Context, w writer, steps []planmodel.SavedStep) ([]resource.Object, error) {
	defer observe.StartPhase(ctx, "record_batch")()
	client := w.client()
	groups := map[string][]string{}
	for _, step := range steps {
		groups[step.Type.Name] = append(groups[step.Type.Name], step.After.Str("handle"))
	}
	existing, err := readSavedRecords(ctx, client, steps)
	if err != nil {
		return nil, err
	}
	payload := []resource.Object{}
	sent := []write.Step{}
	wanted := map[string]bool{}
	for _, step := range steps {
		kind := step.Type
		handle := step.After.Str("handle")
		key := kind.Name + "/" + handle
		if current := existing[key]; current != nil {
			if !matchesReconciliationPlanned(step.After, current) {
				return nil, fmt.Errorf("planned %s handle %s already exists with different content", kind.Singular, handle)
			}
			continue
		}
		record, err := resource.Clone(step.After)
		if err != nil {
			return nil, err
		}
		record["_class"] = resource.Class(kind)
		payload = append(payload, record)
		sent = append(sent, write.Step{Type: kind, After: step.After})
		wanted[key] = true
	}
	unknown := func(err error) error {
		if len(sent) == 0 {
			return err
		}
		outcome := planmodel.Outcome{Outcome: planmodel.Uncertain, Verified: false, Affected: []planmodel.Record{}}
		for _, step := range sent {
			receipt := write.Receipt(step, nil, false)
			receipt.Outcome = planmodel.Uncertain
			outcome.Affected = append(outcome.Affected, receipt)
		}
		return &write.OutcomeError{Result: outcome, Err: err}
	}
	created := map[string]resource.Object{}
	if len(payload) > 0 {
		body, err := resource.Encode(payload)
		if err != nil {
			return nil, err
		}
		resp, err := w.session.Send(ctx, w.change, gramps.Request{Method: "POST", Path: "objects/", Body: body})
		if err != nil {
			if !write.MayHaveCommitted(err) {
				return nil, err
			}
			return resolveLostBatch(ctx, client, steps, wanted, err, unknown)
		}
		// The response is the batch's committed transaction
		// (gramps-web-api v3.26.1 api/resources/objects.py:94-133).
		effects, err := write.TransactionEffects(resp.Body)
		if err != nil {
			return nil, unknown(fmt.Errorf("unexpected batch creation response: %w", err))
		}
		for _, effect := range effects {
			key := effect.Type.Name + "/" + effect.Handle
			if effect.Before != nil || effect.After == nil || !wanted[key] {
				return nil, unknown(fmt.Errorf("batch reported an unexpected %s change at handle %s; inspect the transaction before resuming", effect.Type, effect.Handle))
			}
			created[key] = effect.After
		}
		if len(created) != len(payload) {
			return nil, unknown(fmt.Errorf("batch did not report every planned creation"))
		}
		var cancel context.CancelFunc
		ctx, cancel = write.VerificationContext(ctx)
		defer cancel()
	}
	return readCreatedBatch(ctx, client, steps, groups, created, unknown)
}

// resolveLostBatch reads the planned handles once after a lost batch
// response. Every planned record matching confirms the intended state. The
// batch may still commit if none of its new records are visible yet.
func resolveLostBatch(ctx context.Context, client *gramps.Client, steps []planmodel.SavedStep, sent map[string]bool, cause error, unknown func(error) error) ([]resource.Object, error) {
	stored := make([]resource.Object, len(steps))
	err := write.ResolveLost(ctx, cause, unknown, func(ctx context.Context) (bool, bool, error) {
		current, err := readSavedRecords(ctx, client, steps)
		if err != nil {
			return false, false, err
		}
		present := 0
		for i, step := range steps {
			key := step.Type.Name + "/" + step.After.Str("handle")
			stored[i] = current[key]
			if stored[i] == nil {
				continue
			}
			if !matchesReconciliationPlanned(step.After, stored[i]) {
				return false, false, fmt.Errorf("planned %s %s differs from the batch", step.Type, step.After.Str("handle"))
			}
			if sent[key] {
				present++
			}
		}
		if present > 0 && present < len(sent) {
			return false, false, fmt.Errorf("only %d of %d planned records exist", present, len(sent))
		}
		return present == 0, present == len(sent), nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// One operation owns the immediate state read, recovery/no-op decision,
// gallery adjustment, complete original guard and dispatch. Preflight reads
// remain separate: uploads or other long phases may have occurred since then.
func executeSavedRecord(ctx context.Context, w writer, plan planmodel.Reconciliation, saved planmodel.SavedStep, saveAdjusted func(planmodel.SavedStep) error) (write.Execution, bool, error) {
	client, kind := w.client(), saved.Type
	step := write.Step{Type: kind, Before: saved.Before, After: saved.After, Ref: saved.Ref}
	// Validate linked events before reading the immediate update guard. A
	// recovered no-op does not dispatch PUT and retains its previous semantics.
	validationErr := write.CheckPersonWriteSteps(ctx, client, []write.Step{step})
	read := func() (resource.Version, error) {
		defer observe.StartPhase(ctx, "record_read")()
		return resource.StoredVersion(ctx, client, kind, saved.After.Str("handle"))
	}
	current, err := read()
	if err != nil && !resource.IsNotFound(err) {
		return write.Execution{}, false, err
	}
	if err == nil && matchesReconciliationPlanned(saved.After, current.Record) {
		return write.Execution{Records: []resource.Object{current.Record}, Outcome: write.Unchanged()}, true, nil
	}
	if validationErr != nil {
		return write.Execution{}, false, validationErr
	}
	if saved.Before == nil && err == nil {
		return write.Execution{}, false, fmt.Errorf("planned handle %s already exists with different content", saved.After.Str("handle"))
	}
	if saved.Before != nil {
		if err != nil {
			return write.Execution{}, false, err
		}
		after, reordered, err := preservePendingMediaOrder(saved.Before, saved.After, current.Record)
		if err != nil {
			return write.Execution{}, false, err
		}
		if reordered {
			saved.Before, saved.After = current.Record, after
			if err := saveAdjusted(saved); err != nil {
				return write.Execution{}, false, err
			}
			// Retain freshness after a persisted gallery adjustment.
			current, err = read()
			if err != nil {
				return write.Execution{}, false, err
			}
		}
	}
	step.Before, step.After = saved.Before, saved.After
	if plan.Limits.MaxRecordChanges > 0 && planmodel.ChangesEventPrimaries(saved) {
		// Earlier steps or other clients may have linked people to the event
		// since the preflight bound it, so bound it again before its PUT.
		if err := write.RequireEventEffectVisibility(ctx, client); err != nil {
			return write.Execution{}, false, err
		}
		if err := checkEventBound(ctx, client, saved, plan.Steps); err != nil {
			return write.Execution{}, false, err
		}
	}
	endWrite := observe.StartPhase(ctx, "record_write")
	defer endWrite()
	result, err := w.session.ExecuteStored(observe.WithoutProgress(ctx), w.change, step, current)
	return result, false, err
}

// Missing planned creations are allowed. Every present record is read in full
// from the native database, with fresh caches and exhaustive bounded reads.
func readSavedRecords(ctx context.Context, client *gramps.Client, steps []planmodel.SavedStep) (map[string]resource.Object, error) {
	groups := map[string][]string{}
	optional := map[string][]string{}
	for _, step := range steps {
		groups[step.Type.Name] = append(groups[step.Type.Name], step.After.Str("handle"))
		if step.Before == nil && step.Stored == nil {
			optional[step.Type.Name] = append(optional[step.Type.Name], step.After.Str("handle"))
		}
	}
	records := map[string]resource.Object{}
	for _, kind := range resource.Types {
		handles := groups[kind.Name]
		if len(handles) == 0 {
			continue
		}
		fresh, err := resource.StoredBatch(ctx, client, kind, handles, optional[kind.Name], nil)
		if err != nil {
			return nil, fmt.Errorf("cannot read saved %s records: %w", kind.Name, err)
		}
		for handle, record := range fresh {
			if record != nil {
				records[kind.Name+"/"+handle] = record
			}
		}
	}
	return records, nil
}

func readCreatedBatch(ctx context.Context, client *gramps.Client, steps []planmodel.SavedStep, groups map[string][]string, created map[string]resource.Object, unknown func(error) error) ([]resource.Object, error) {
	// Later reconcile and import comparisons read rendered snapshots. A new
	// lookup guarantees fresh reads, never the pre-send cache.
	rendered := resource.NewLookup(client)
	for _, kind := range resource.Types {
		if err := rendered.Batch(ctx, kind, groups[kind.Name]); err != nil {
			return nil, unknown(fmt.Errorf("batch was stored but reading its records failed: %w", err))
		}
	}
	stored := make([]resource.Object, len(steps))
	for i, step := range steps {
		kind := step.Type
		handle := step.After.Str("handle")
		current, err := rendered.ByHandle(ctx, kind, handle)
		if err != nil {
			return nil, unknown(err)
		}
		if native := created[kind.Name+"/"+handle]; native != nil && native.Str("change") != current.Str("change") {
			return nil, unknown(fmt.Errorf("batch %s %s changed after it was stored", kind.Singular, handle))
		}
		stored[i] = current
	}
	return stored, nil
}
