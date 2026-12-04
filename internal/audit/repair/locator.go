package repair

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

// PlanLocators builds one reconciliation plan from proposed blank-locator
// edits. No native writes are sent. The caller can publish the verified plan
// for review with reconcile check.
func PlanLocators(ctx context.Context, client *gramps.Client, scope audit.AuditOptions, size int, limits planmodel.PlanLimits) (audit.LocatorBatch, planmodel.Reconciliation, error) {
	var empty planmodel.Reconciliation
	if err := limits.Validate(); err != nil {
		return audit.LocatorBatch{}, empty, err
	}
	if size < 1 || size > audit.MaxLocatorBatch {
		return audit.LocatorBatch{}, empty, fault.InvalidInput(errors.New("locator batch size must be between 1 and 25"))
	}
	limits = limits.Tighten(planmodel.PlanLimits{MaxRecordChanges: size})
	batch, err := audit.NewReader(client).LocatorCandidates(ctx, scope, limits.MaxRecordChanges)
	if err != nil || len(batch.Proposals) == 0 {
		return batch, empty, err
	}
	ops, guards := locatorOperations(batch.Proposals)
	plan, err := reconcile.Prepare(ctx, client, ops)
	if err != nil {
		return batch, empty, err
	}
	if err := checkLocatorPlan(plan, batch, guards); err != nil {
		return batch, empty, err
	}
	if err := reconcile.SetLimits(&plan, limits); err != nil {
		return batch, empty, err
	}
	return batch, plan, nil
}

func locatorGuardKey(record resource.RecordSnapshot) string {
	return record.Type.Name + "/" + record.Record.Str("handle")
}

func locatorOperations(proposals []audit.LocatorProposal) ([]planmodel.Operation, map[string]resource.RecordSnapshot) {
	var ops []planmodel.Operation
	guards := map[string]resource.RecordSnapshot{}
	for _, proposal := range proposals {
		ops = append(ops, planmodel.Operation{
			Type: resource.Citations.Singular, Ref: "handle:" + proposal.Citation.Handle,
			Input: resource.Object{"page": proposal.Page},
		})
		for _, guard := range proposal.Guards {
			guards[locatorGuardKey(guard)] = guard
		}
	}
	for _, key := range slices.Sorted(maps.Keys(guards)) {
		guard := guards[key]
		// A no-op operation retains the read as a guard without writing it.
		ops = append(ops, planmodel.Operation{Type: guard.Type.Singular, Ref: "handle:" + guard.Record.Str("handle"), Input: resource.Object{}})
	}
	return ops, guards
}

// Prepare uses a fresh planning lookup; compare the completed plan to the
// actual snapshots used for selection before its native guards can be saved.
func checkLocatorPlan(plan planmodel.Reconciliation, batch audit.LocatorBatch, guards map[string]resource.RecordSnapshot) error {
	if plan.Tree != batch.Tree || len(plan.Steps) != len(batch.Proposals) ||
		len(plan.Families)+len(plan.Uploads)+len(plan.Merges) != 0 {
		return fault.StaleReview(errors.New("tree or locator plan changed during preparation; rerun the planner"))
	}
	proposals := map[string]audit.LocatorProposal{}
	for _, proposal := range batch.Proposals {
		proposals[proposal.Citation.Handle] = proposal
	}
	for _, step := range plan.Steps {
		handle := step.Before.Str("handle")
		p, ok := proposals[handle]
		if !ok || step.Type != resource.Citations || !reflect.DeepEqual(step.Before, p.Original) {
			return fault.StaleReview(fmt.Errorf("citation %s changed during locator preparation; rerun the planner", step.Before.Str("gramps_id")))
		}
		expected := maps.Clone(p.Original)
		expected["page"] = p.Page
		if !reflect.DeepEqual(step.After, expected) {
			return fault.StaleReview(fmt.Errorf("locator plan changes other fields on citation %s", p.Citation.GrampsID))
		}
		delete(proposals, handle)
	}
	for _, guard := range plan.Guards {
		key := locatorGuardKey(guard)
		expected, ok := guards[key]
		if !ok || !reflect.DeepEqual(expected.Record, guard.Record) {
			return fault.StaleReview(fmt.Errorf("linked evidence %s changed during locator preparation; rerun the planner", guard.Record.Str("gramps_id")))
		}
		delete(guards, key)
	}
	if len(guards) != 0 {
		return fault.StaleReview(errors.New("locator plan omitted an evidence guard; rerun the planner"))
	}
	return nil
}
