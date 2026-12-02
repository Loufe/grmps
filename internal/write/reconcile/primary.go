package reconcile

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// RepairPrimary repairs one pending person's reference order,
// preserving the plan's chosen event identities, and saves the plan under the
// write lock. A dry run checks and previews the repair without locking or
// saving. It never writes the tree or advances progress.
// The live record must equal Before or the written After, allowing only native
// vital-index recalculation and known empty defaults. Unrelated changes,
// including unknown fields, remain conflicts.
func RepairPrimary(ctx context.Context, r write.Runtime, path string, number int, dryRun bool) (PrimaryRepair, error) {
	if dryRun {
		return repairReconciliationPrimary(ctx, r.Client(), path, number, false)
	}
	session, err := acquirePlan(ctx, r, path)
	if err != nil {
		return PrimaryRepair{}, err
	}
	defer session.Close()
	if err := session.Active(); err != nil {
		return PrimaryRepair{}, err
	}
	return repairReconciliationPrimary(ctx, session.Client(), path, number, true)
}

// PrimaryRepair is a repair-primary result: the plan and step repaired, the person, whether the saved plan changed, the birth and death events kept and the reference order changes.
type PrimaryRepair struct {
	write.PreviewHead
	Plan             string                        `json:"plan"`
	Step             int                           `json:"step"`
	Person           resource.TitledRef            `json:"person"`
	SavedPlanUpdated bool                          `json:"saved_plan_updated"`
	Completed        int                           `json:"completed"`
	PrimaryEvents    map[string]resource.RecordRef `json:"primary_events"`
	Changes          []resource.Object             `json:"changes"`
}

func (r PrimaryRepair) RenderText(p *output.Layout) {
	p.Line("Repair primary events", r.Person.GrampsID, r.Person.Title)
	p.Fields(output.Field("Plan", r.Plan), output.Field("Step", r.Step), output.Field("Saved plan updated", r.SavedPlanUpdated))
	p.Fields(output.Field("Birth event", r.PrimaryEvents["birth"].GrampsID), output.Field("Death event", r.PrimaryEvents["death"].GrampsID))
	planmodel.RecordDiff{RecordRef: resource.RecordRef{Type: resource.People.Singular}, Changes: r.Changes}.RenderChanges(p)
	r.PreviewHead.RenderText(p)
}

func repairReconciliationPrimary(ctx context.Context, client *gramps.Client, path string, number int, save bool) (PrimaryRepair, error) {
	plan, err := Load(ctx, path)
	if err != nil {
		return PrimaryRepair{}, err
	}
	if number <= plan.Completed || number > len(plan.Steps) {
		return PrimaryRepair{}, fmt.Errorf("step must name a pending record between %d and %d", plan.Completed+1, len(plan.Steps))
	}
	step := &plan.Steps[number-1]
	if step.Type != resource.People || step.Before == nil {
		return PrimaryRepair{}, fmt.Errorf("repair-primary requires a pending person update")
	}
	if err := checkReconciliationBinding(ctx, client, plan); err != nil {
		return PrimaryRepair{}, err
	}
	after, err := resource.Clone(step.After)
	if err != nil {
		return PrimaryRepair{}, err
	}
	selections, err := normalizePlannedPrimaryEvents(ctx, client, after)
	if err != nil {
		return PrimaryRepair{}, err
	}
	current, err := resource.Stored(ctx, client, resource.People, after.Str("handle"))
	if err != nil {
		return PrimaryRepair{}, err
	}
	lookup := resource.NewLookup(client)
	if err := checkPrimaryRepairState(ctx, lookup, *step, after, current); err != nil {
		return PrimaryRepair{}, err
	}
	if err := checkRepairedPrimaryIndices(ctx, lookup, after); err != nil {
		return PrimaryRepair{}, err
	}
	changes := resource.Changes(step.After, after)
	updated := false
	if save && len(changes) > 0 {
		if err := ctx.Err(); err != nil {
			return PrimaryRepair{}, err
		}
		step.Before, step.After = current, after
		if err := saveReconciliation(ctx, path, plan, planFiles{}); err != nil {
			return PrimaryRepair{}, err
		}
		updated = true
	}
	return PrimaryRepair{PreviewHead: write.PreviewHead{DryRun: !save}, Plan: path, Step: number, SavedPlanUpdated: updated, Person: resource.TitledRefOf(resource.People, after), Completed: plan.Completed, PrimaryEvents: selections, Changes: changes}, nil
}

// normalizePlannedPrimaryEvents reorders references without changing the chosen event identities, checking each choice against its live event first.
func normalizePlannedPrimaryEvents(ctx context.Context, client *gramps.Client, after resource.Object) (map[string]resource.RecordRef, error) {
	selections := map[string]resource.RecordRef{}
	for _, primary := range []string{"birth", "death"} {
		field := primary + "_ref_index"
		if after[field] == nil {
			continue
		}
		index, err := strconv.Atoi(after.Str(field))
		refs := resource.List(after["event_ref_list"])
		if err != nil || index < -1 || index >= len(refs) {
			return nil, fmt.Errorf("planned %s is invalid", resource.People.Kind().FieldLabel(field))
		}
		if index == -1 {
			continue
		}
		handle := refs[index].Str("ref")
		event, err := resource.Stored(ctx, client, resource.Events, handle)
		if err != nil {
			return nil, err
		}
		if err := resource.ValidateEventSelection(event.Str("type"), refs[index].Str("role"), primary); err != nil {
			return nil, err
		}
		selections[primary] = resource.RefOf(resource.Events, event)
		if err := resource.SelectPrimaryEventReference(after, primary, index); err != nil {
			return nil, err
		}
	}
	return selections, nil
}

// checkPrimaryRepairState permits only an untouched step, its native committed state, or the already normalized result. All unrelated fields remain guards.
func checkPrimaryRepairState(ctx context.Context, lookup *resource.Lookup, step planmodel.SavedStep, after, current resource.Object) error {
	beforeField, err := write.SnapshotDifference(step.Before, current, false)
	if err != nil {
		return err
	}
	expected, err := write.PersonWithNativeDefaults(step.After)
	if err != nil {
		return err
	}
	actual, err := resource.Clone(current)
	if err != nil {
		return err
	}
	for _, field := range resource.PrimaryEventFields {
		delete(expected, field)
		delete(actual, field)
	}
	committedField, err := write.SnapshotDifference(expected, actual, true)
	if err != nil {
		return err
	}
	normalized, err := write.PersonWithNativeDefaults(after)
	if err != nil {
		return err
	}
	normalizedField, err := write.SnapshotDifference(normalized, current, true)
	if err != nil {
		return err
	}
	if beforeField != "" && committedField != "" && normalizedField != "" {
		return fmt.Errorf("person changed outside the planned primary-index normalization (field %s); plan unchanged", resource.People.Kind().FieldLabel(committedField))
	}
	if beforeField != "" && normalizedField != "" {
		indices, err := write.NativePrimaryIndices(ctx, lookup, current)
		if err != nil {
			return err
		}
		for field, index := range indices {
			if current.Str(field) != strconv.Itoa(index) {
				return fmt.Errorf("person primary choice changed outside native index recalculation (field %s); plan unchanged", resource.People.Kind().FieldLabel(field))
			}
		}
	}
	return nil
}

func checkRepairedPrimaryIndices(ctx context.Context, lookup *resource.Lookup, after resource.Object) error {
	indices, err := write.NativePrimaryIndices(ctx, lookup, after)
	if err != nil {
		return err
	}
	for field, index := range indices {
		if after[field] != nil && after.Str(field) != strconv.Itoa(index) {
			return fmt.Errorf("native person updates cannot retain the planned %s; select the intended event or clear its Primary roles before repair", resource.People.Kind().FieldLabel(field))
		}
	}
	return nil
}
