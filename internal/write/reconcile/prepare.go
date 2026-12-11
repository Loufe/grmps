package reconcile

import (
	"context"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/media"
)

// Prepare builds a guarded, resumable plan without writing server
// records. Operations and combined snapshots are ordered before execution.
func Prepare(ctx context.Context, client *gramps.Client, operations []planmodel.Operation) (planmodel.Reconciliation, error) {
	order, err := orderReconciliationOperations(operations)
	if err != nil {
		return planmodel.Reconciliation{}, err
	}
	return prepare(ctx, client, operations, order)
}

func prepare(ctx context.Context, client *gramps.Client, operations []planmodel.Operation, order []orderedOperation) (planmodel.Reconciliation, error) {
	server, tree, err := endpoint.Binding(ctx, client)
	if err != nil {
		return planmodel.Reconciliation{}, err
	}
	plan := planmodel.Reconciliation{Server: server, Tree: tree, Steps: []planmodel.SavedStep{}, Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}}
	lookup := resource.NewPlanningLookup(client)
	if err := resolveOperationReferences(ctx, lookup, operations); err != nil {
		return plan, err
	}
	positions := map[string]int{}
	for _, prepared := range order {
		i := prepared.index
		if operations[i].Merge != nil {
			continue // Reviewed against the final planned states below.
		}
		if err := planReconciliationOperation(ctx, lookup, &plan, positions, operations[i], prepared); err != nil {
			return plan, fmt.Errorf("operation %d: %w", i+1, err)
		}
	}
	plan.Families, err = write.PlanSavedFamilies(ctx, lookup, operations)
	if err != nil {
		return plan, err
	}
	plan.Steps, err = orderReconciliationSteps(plan.Steps)
	if err != nil {
		return plan, err
	}
	for _, step := range plan.Steps {
		if step.Type == resource.People && step.Before != nil {
			if err := write.CheckPersonWrite(ctx, lookup, step.After); err != nil {
				return plan, err
			}
		}
	}
	if err := planSavedMerges(ctx, client, lookup, operations, &plan); err != nil {
		return plan, err
	}
	if err := guardReconciliationOriginals(lookup, &plan); err != nil {
		return plan, err
	}
	if err := boundEventRecordChanges(ctx, client, &plan); err != nil {
		return plan, err
	}
	return plan, nil
}

// resolveOperationReferences resolves every existing record the operations
// name in one batch per type. Handles of records the plan creates and earlier
// results ($key) need no server read.
func resolveOperationReferences(ctx context.Context, lookup *resource.Lookup, operations []planmodel.Operation) error {
	created := map[string]bool{}
	for _, op := range operations {
		if op.Ref == "" && op.Input.Str("handle") != "" {
			kind, _ := resource.Find(op.Type)
			created[kind.Name+"/"+op.Input.Str("handle")] = true
		}
	}
	groups := map[string][]string{}
	for _, op := range operations {
		kind, _ := resource.Find(op.Type)
		handle, direct := resource.HandleReference(op.Ref)
		if op.Ref != "" && !strings.HasPrefix(op.Ref, "$") && (!direct || !created[kind.Name+"/"+handle]) {
			groups[kind.Name] = append(groups[kind.Name], op.Ref)
		}
	}
	for _, kind := range resource.Types {
		if err := lookup.Resolve(ctx, kind, groups[kind.Name]); err != nil {
			return err
		}
	}
	return nil
}

// planReconciliationOperation plans one operation, combining its steps with
// earlier steps on the same records and remembering its result for later
// operations.
func planReconciliationOperation(ctx context.Context, lookup *resource.Lookup, plan *planmodel.Reconciliation, positions map[string]int, op planmodel.Operation, prepared orderedOperation) error {
	kind, _ := resource.Find(op.Type)
	mutation, err := planOperationMutation(ctx, lookup, plan, kind, op, prepared)
	if err != nil {
		return err
	}
	record := mutation.PlannedRecord()
	for _, step := range mutation.Steps {
		if step.Before != nil && len(resource.Changes(step.Before, step.After)) == 0 {
			continue
		}
		key := step.Type.Name + "/" + step.After.Str("handle")
		if index, exists := positions[key]; exists {
			if err := combinePlannedStep(&plan.Steps[index], step); err != nil {
				return err
			}
		} else {
			positions[key] = len(plan.Steps)
			plan.Steps = append(plan.Steps, planmodel.SavedStep{Type: step.Type, Before: step.Before, After: step.After, Ref: step.Ref})
		}
		if err := lookup.Remember(step.Type, step.After); err != nil {
			return err
		}
	}
	if err := lookup.Remember(kind, record); err != nil {
		return err
	}
	if op.Key == "" {
		return nil
	}
	if err := lookup.RememberAlias(kind, "$"+op.Key, record); err != nil {
		return err
	}
	plan.Results[op.Key] = planmodel.ResultReference{Type: kind.Singular, Handle: record.Str("handle"), GrampsID: record.Str("gramps_id")}
	return nil
}

// planOperationMutation dispatches an operation to the planner for its kind.
func planOperationMutation(ctx context.Context, lookup *resource.Lookup, plan *planmodel.Reconciliation, kind resource.Type, op planmodel.Operation, prepared orderedOperation) (write.MutationPlan, error) {
	switch {
	case op.Transfer != nil:
		return write.PlanEventTransfer(ctx, lookup, op)
	case op.Task != nil:
		return write.PlanTask(ctx, lookup, op.Ref, *op.Task)
	case len(prepared.lists.names)+len(prepared.lists.urls)+len(prepared.lists.links) > 0:
		return prepared.planSavedLists(ctx, lookup, kind, op.Ref)
	case op.Upload != nil || kind == resource.Media && (len(op.To) > 0 || len(op.MediaLinks) > 0):
		mutation, upload, err := media.PlanSaved(ctx, lookup, op, prepared.mutation, prepared.uploadPatch)
		if upload != nil {
			plan.Uploads = append(plan.Uploads, *upload)
		}
		return mutation, err
	case len(op.EventLinks) > 0:
		return prepared.mutation.PlanEvent(ctx, lookup, write.EventLinks(op.EventLinks))
	case len(op.To) > 0:
		return prepared.mutation.PlanEvidence(ctx, lookup, op.To)
	}
	return prepared.mutation.Plan(ctx, lookup)
}

// guardReconciliationOriginals guards every record the plan read but does not
// write.
func guardReconciliationOriginals(lookup *resource.Lookup, plan *planmodel.Reconciliation) error {
	originals, err := lookup.Originals()
	if err != nil {
		return err
	}
	plan.AddGuards(originals...)
	return nil
}
