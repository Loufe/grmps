package reconcile

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// Family changes run after their ordinary prerequisites. Server-side list changes
// are replayed into expected snapshots before checking a resumed plan. Only a
// family matching its planned state authorizes those specific list changes.
func familyState(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation) (planmodel.Reconciliation, []CheckEntry, error) {
	states := []CheckEntry{}
	if plan.FamiliesCompleted < 0 || plan.FamiliesCompleted > len(plan.Families) {
		return plan, states, fmt.Errorf("invalid family progress")
	}
	handles := make([]string, len(plan.Families))
	for i, family := range plan.Families {
		handles[i] = family.After.Str("handle")
	}
	stored, err := resource.StoredBatch(ctx, client, resource.Families, handles, nil, nil)
	if err != nil {
		return plan, states, err
	}
	for i, family := range plan.Families {
		handle := handles[i]
		current := stored[handle]
		applied := current != nil && matchesReconciliationPlanned(family.After, current)
		if applied {
			base, err := plannedRecord(plan, resource.Families, handle)
			if err != nil {
				return plan, states, err
			}
			for _, field := range []string{"father_handle", "mother_handle", "child_ref_list"} {
				base[field] = family.After[field]
			}
			if field, err := reconciliationSnapshotDifference(base, current, true); err != nil {
				return plan, states, err
			} else if field != "" {
				return plan, states, fmt.Errorf("family %s changed outside its planned members (field %s)", handle, resource.Families.Kind().FieldLabel(field))
			}
		}
		state := CheckEntry{RecordRef: resource.RefOf(resource.Families, family.After), State: "ready"}
		if i < plan.FamiliesCompleted {
			field, err := reconciliationSnapshotDifference(family.Stored, current, true)
			if err != nil {
				return plan, states, err
			}
			if family.Stored == nil || field != "" {
				return plan, states, fmt.Errorf("completed family %s changed (field %s)", handle, resource.Families.Kind().FieldLabel(field))
			}
			state.State = "completed"
		} else if applied {
			state.State = "applied"
		}
		states = append(states, state)
		if !applied {
			continue
		}
		plan, err = replayFamilyState(plan, family, current)
		if err != nil {
			return plan, states, err
		}
	}
	return plan, states, nil
}

// Replay only the side effects authorized by this family write.
// Full live family checks remain in familyState at check/resume boundaries.
func replayFamilyState(plan planmodel.Reconciliation, family planmodel.SavedFamily, current resource.Object) (planmodel.Reconciliation, error) {
	handle := family.After.Str("handle")
	for j, step := range plan.Steps {
		if j >= plan.Completed {
			continue
		}
		if step.Type == resource.Families && step.After.Str("handle") == handle {
			plan.Steps[j].Stored = current
		}
		if step.Type == resource.People {
			updated, err := familyExpected(step.Stored, family)
			if err != nil {
				return plan, err
			}
			plan.Steps[j].Stored = updated
		}
	}
	for j, guard := range plan.Guards {
		if guard.Type == resource.Families && guard.Record.Str("handle") == handle {
			plan.Guards[j].Record = current
		}
		if guard.Type == resource.People {
			updated, err := familyExpected(guard.Record, family)
			if err != nil {
				return plan, err
			}
			plan.Guards[j].Record = updated
		}
	}
	return plan, nil
}
func familyExpected(before resource.Object, family planmodel.SavedFamily) (resource.Object, error) {
	participant := false
	for _, person := range family.People {
		if before.Str("handle") == person.Handle {
			participant = true
			break
		}
	}
	if !participant {
		return before, nil
	}
	after, err := resource.Clone(before)
	if err != nil {
		return nil, err
	}
	for _, person := range family.People {
		if before.Str("handle") != person.Handle {
			continue
		}
		add, remove := []string{}, []string{}
		if person.Present {
			add = append(add, family.After.Str("handle"))
		} else {
			remove = append(remove, family.After.Str("handle"))
		}
		if err := resource.EditHandleList(after, person.List, add, remove); err != nil {
			return nil, err
		}
	}
	return after, nil
}
func plannedRecord(plan planmodel.Reconciliation, kind resource.Type, handle string) (resource.Object, error) {
	if i := plan.StepIndex(kind, handle); i >= 0 && plan.Steps[i].Stored != nil {
		return resource.Clone(plan.Steps[i].Stored)
	}
	if i := plan.GuardIndex(kind, handle); i >= 0 {
		return resource.Clone(plan.Guards[i].Record)
	}
	return nil, fmt.Errorf("family participant %s/%s has no guarded snapshot", kind, handle)
}

func applyFamilies(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, readyAfter []int, files planFiles) (planmodel.Reconciliation, error) {
	if plan.FamiliesCompleted == len(plan.Families) || readyAfter[plan.FamiliesCompleted] > plan.Completed {
		return plan, nil
	}
	defer observe.StartPhase(ctx, "family_write")()
	for i := plan.FamiliesCompleted; i < len(plan.Families); i++ {
		if readyAfter[i] > plan.Completed {
			break
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "families", Current: i + 1, Total: len(plan.Families), Message: fmt.Sprintf("Family %d/%d: verify members", i+1, len(plan.Families))})
		var err error
		if plan, err = applyFamily(ctx, w, path, plan, i, files); err != nil {
			return plan, err
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "families", Current: i + 1, Total: len(plan.Families), Final: i+1 == len(plan.Families), Message: fmt.Sprintf("Family %d/%d stored and saved", i+1, len(plan.Families))})
	}
	return plan, nil
}

// applyFamily writes one planned family membership, or adopts it when an
// interrupted run already applied it, then checkpoints it.
func applyFamily(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, i int, files planFiles) (planmodel.Reconciliation, error) {
	client, family := w.client(), plan.Families[i]
	write, err := planFamilyWrite(ctx, client, plan, family)
	if err != nil {
		return plan, err
	}
	var stored resource.Object
	if write.applied {
		stored, err = resource.Stored(ctx, client, resource.Families, family.After.Str("handle"))
		if err != nil {
			return plan, err
		}
		if field, err := reconciliationSnapshotDifference(write.after, stored, true); err != nil {
			return plan, err
		} else if field != "" {
			return plan, fmt.Errorf("family %s changed outside its planned members (field %s)", family.After.Str("handle"), resource.Families.Kind().FieldLabel(field))
		}
	} else if plan, stored, err = executeFamilyWrite(ctx, w, path, plan, i, write.step, files); err != nil {
		return plan, err
	}
	plan.Families[i].Stored = stored
	plan.FamiliesCompleted = i + 1
	plan, err = replayFamilyState(plan, family, stored)
	if err != nil {
		return plan, err
	}
	return plan, checkpointReconciliation(ctx, path, plan, files)
}

// familyWrite is a family membership write checked against the guarded
// snapshots: the family with its planned members, or none when the membership
// is already applied. The server updates the members' links.
type familyWrite struct {
	applied bool
	after   resource.Object
	step    write.Step
}

func planFamilyWrite(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation, family planmodel.SavedFamily) (familyWrite, error) {
	current, err := resource.Stored(ctx, client, resource.Families, family.After.Str("handle"))
	if err != nil {
		return familyWrite{}, err
	}
	pending := familyWrite{applied: matchesReconciliationPlanned(family.After, current)}
	before, err := plannedRecord(plan, resource.Families, family.After.Str("handle"))
	if err != nil {
		return familyWrite{}, err
	}
	if !pending.applied {
		if field, err := reconciliationSnapshotDifference(before, current, true); err != nil {
			return familyWrite{}, err
		} else if field != "" {
			return familyWrite{}, fault.StaleReview(fmt.Errorf("family changed since preparation (field %s)", resource.Families.Kind().FieldLabel(field)))
		}
	}
	if pending.after, err = resource.Clone(current); err != nil {
		return familyWrite{}, err
	}
	for _, field := range []string{"father_handle", "mother_handle", "child_ref_list"} {
		pending.after[field] = family.After[field]
	}
	pending.step = write.Step{Type: resource.Families, Before: current, After: pending.after}
	seen := map[string]bool{}
	for _, person := range family.People {
		if seen[person.Handle] {
			continue
		}
		seen[person.Handle] = true
		if err := familyMemberCheck(ctx, client, plan, family, person.Handle, pending.applied); err != nil {
			return familyWrite{}, err
		}
	}
	return pending, nil
}

// familyMemberCheck checks that a member still matches its guarded snapshot,
// with the planned membership when it is already applied.
func familyMemberCheck(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation, family planmodel.SavedFamily, handle string, applied bool) error {
	base, err := plannedRecord(plan, resource.People, handle)
	if err != nil {
		return err
	}
	if applied {
		if base, err = familyExpected(base, family); err != nil {
			return err
		}
	}
	actual, err := resource.Stored(ctx, client, resource.People, handle)
	if err != nil {
		return err
	}
	if field, err := reconciliationSnapshotDifference(base, actual, true); err != nil {
		return err
	} else if field != "" {
		return fmt.Errorf("family participant %s changed (field %s)", handle, resource.People.Kind().FieldLabel(field))
	}
	return nil
}

// executeFamilyWrite runs a family write and settles it like a record step.
func executeFamilyWrite(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, i int, step write.Step, files planFiles) (planmodel.Reconciliation, resource.Object, error) {
	execution, err := w.session.ExecuteWith(ctx, w.change, []write.Step{step})
	return renderedWrite(ctx, w.client(), path, plan, execution, err, planmodel.PendingTarget{Phase: planmodel.PendingFamilies, Index: i, Type: resource.Families, Handle: plan.Families[i].After.Str("handle")}, files)
}
