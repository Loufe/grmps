package reconcile

import (
	"context"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// checkCurrentPlanLimits requires complete backlink visibility before trusting an event
// effect bound. Native writes also reject private proxies, but their filtered
// reads cannot prove a complete count during preparation or after a role change.
func checkCurrentPlanLimits(ctx context.Context, client *gramps.Client, limits planmodel.PlanLimits, plan planmodel.Reconciliation) error {
	if err := limits.Validate(); err != nil {
		return err
	}
	if err := requireEventVisibility(ctx, client, limits, plan); err != nil {
		return err
	}
	return limits.Check(plan)
}

func requireEventVisibility(ctx context.Context, client *gramps.Client, limits planmodel.PlanLimits, plan planmodel.Reconciliation) error {
	if limits.MaxRecordChanges == 0 || !slices.ContainsFunc(plan.Steps, planmodel.ChangesEventPrimaries) {
		return nil
	}
	return write.RequireEventEffectVisibility(ctx, client)
}

// SetLimits checks a bounded plan under the verified full privacy scope
// before publishing it. It never changes a saved plan.
func SetLimits(ctx context.Context, client *gramps.Client, plan *planmodel.Reconciliation, limits planmodel.PlanLimits) error {
	plan.Limits = limits
	if err := limits.Validate(); err != nil {
		return err
	}
	if err := requireEventVisibility(ctx, client, limits, *plan); err != nil {
		return err
	}
	return limits.Check(*plan)
}

// boundEventRecordChanges stores the record-change bound of each event-type
// edit, as a reviewed merge stores its own. Later link corrections only detach
// events from people, so they never raise a bound.
func boundEventRecordChanges(ctx context.Context, client *gramps.Client, plan *planmodel.Reconciliation) error {
	for i, step := range plan.Steps {
		if planmodel.ChangesEventPrimaries(step) {
			changes, err := write.EventRecordChanges(ctx, client, step.After.Str("handle"), plan.Steps)
			if err != nil {
				return err
			}
			plan.Steps[i].RecordChanges = changes
		}
	}
	return nil
}

// checkEventRecordChanges bounds each pending event-type edit again from live
// backlinks and refuses one that may now change more records than reviewed.
func checkEventRecordChanges(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation) error {
	for _, step := range plan.Steps[plan.Completed:] {
		if !planmodel.ChangesEventPrimaries(step) {
			continue
		}
		current, err := resource.Stored(ctx, client, resource.Events, step.After.Str("handle"))
		if err != nil {
			return err
		}
		if matchesReconciliationPlanned(step.After, current) {
			continue // A lost response is recovered without dispatch.
		}
		if err := checkEventBound(ctx, client, step, plan.Steps); err != nil {
			return err
		}
	}
	return nil
}

// checkEventBound bounds one event-type edit from live backlinks and refuses
// it if it may now change more records than its reviewed bound, which the
// plan's declaration counted.
func checkEventBound(ctx context.Context, client *gramps.Client, step planmodel.SavedStep, planned []planmodel.SavedStep) error {
	changes, err := write.EventRecordChanges(ctx, client, step.After.Str("handle"), planned)
	if err != nil {
		return err
	}
	if changes > step.RecordChanges {
		return fault.StaleReview(fmt.Errorf("editing event %s may now change %d records, more than the reviewed %d; prepare a new plan", step.After.Str("gramps_id"), changes, step.RecordChanges))
	}
	return nil
}
