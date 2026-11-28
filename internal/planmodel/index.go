package planmodel

import (
	"slices"

	"github.com/Loufe/grmps/internal/resource"
)

// StepIndex returns the index of the planned step writing the typed record, or
// -1.
func (plan Reconciliation) StepIndex(typ resource.Type, handle string) int {
	return slices.IndexFunc(plan.Steps, func(step SavedStep) bool { return step.Type == typ && step.After.Str("handle") == handle })
}

// GuardIndex returns the index of the guard for the typed record, or -1.
func (plan Reconciliation) GuardIndex(typ resource.Type, handle string) int {
	return slices.IndexFunc(plan.Guards, func(guard resource.RecordSnapshot) bool {
		return guard.Type == typ && guard.Record.Str("handle") == handle
	})
}

// FamilyIndex returns the index of the planned family write, or -1.
func (plan Reconciliation) FamilyIndex(handle string) int {
	return slices.IndexFunc(plan.Families, func(family SavedFamily) bool { return family.After.Str("handle") == handle })
}

// Covers reports whether a step or guard already records the typed record's
// planned or original state.
func (plan Reconciliation) Covers(typ resource.Type, handle string) bool {
	return plan.StepIndex(typ, handle) >= 0 || plan.GuardIndex(typ, handle) >= 0
}

// AddGuards guards, in order, each record that no step or earlier guard
// covers, so a record read several times is guarded once.
func (plan *Reconciliation) AddGuards(guards ...resource.RecordSnapshot) {
	type record struct {
		typ    resource.Type
		handle string
	}
	covered := map[record]bool{}
	for _, step := range plan.Steps {
		covered[record{step.Type, step.After.Str("handle")}] = true
	}
	for _, guard := range plan.Guards {
		covered[record{guard.Type, guard.Record.Str("handle")}] = true
	}
	for _, guard := range guards {
		key := record{guard.Type, guard.Record.Str("handle")}
		if !covered[key] {
			plan.Guards = append(plan.Guards, guard)
			covered[key] = true
		}
	}
}

// RemoveGuard drops the guard for a record that a new step now writes.
func (plan *Reconciliation) RemoveGuard(typ resource.Type, handle string) {
	plan.Guards = slices.DeleteFunc(plan.Guards, func(guard resource.RecordSnapshot) bool {
		return guard.Type == typ && guard.Record.Str("handle") == handle
	})
}
