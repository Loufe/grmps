package planmodel

import (
	"maps"
	"slices"

	"github.com/Loufe/grmps/internal/resource"
)

// Clone returns a plan owning every nested progress record, slice, map and
// pointer, so speculative checks and replays never change the caller's plan.
// The body's Provenance is fixed at preparation and never mutated afterwards,
// so the clone shares it instead of copying its potentially large baseline
// bundle. Nil and empty values keep their distinction.
func (plan Reconciliation) Clone() (Reconciliation, error) {
	c := &cloner{}
	out := plan
	out.NativeEffects = cloneEach(plan.NativeEffects, c.recordEffect)
	out.NativeDiffComplete = clonePointer(plan.NativeDiffComplete)
	out.Pending = c.pendingWrite(plan.Pending)
	out.Steps = cloneEach(plan.Steps, c.savedStep)
	out.Results = maps.Clone(plan.Results)
	out.Guards = cloneEach(plan.Guards, c.snapshot)
	out.Families = cloneEach(plan.Families, c.savedFamily)
	out.Uploads = cloneEach(plan.Uploads, func(upload SavedUpload) SavedUpload {
		upload.Original = c.object(upload.Original)
		return upload
	})
	out.Merges = cloneEach(plan.Merges, c.savedMerge)
	if c.err != nil {
		return Reconciliation{}, c.err
	}
	return out, nil
}

// cloner keeps the first copy failure so nested copies stay linear.
type cloner struct{ err error }

func (c *cloner) object(record resource.Object) resource.Object {
	if c.err != nil || record == nil {
		return nil
	}
	out, err := resource.Clone(record)
	c.err = err
	return out
}

func (c *cloner) snapshot(snapshot resource.RecordSnapshot) resource.RecordSnapshot {
	snapshot.Record = c.object(snapshot.Record)
	return snapshot
}

func (c *cloner) recordEffect(effect RecordEffect) RecordEffect {
	effect.Before, effect.After = c.object(effect.Before), c.object(effect.After)
	return effect
}

func (c *cloner) outcomePointer(outcome *Outcome) *Outcome {
	if outcome == nil {
		return nil
	}
	out := *outcome
	out.Affected = cloneEach(outcome.Affected, func(record Record) Record {
		record.Changed = slices.Clone(record.Changed)
		return record
	})
	out.Recovery = slices.Clone(outcome.Recovery)
	out.DiffComplete = clonePointer(outcome.DiffComplete)
	return &out
}

func (c *cloner) pendingWrite(pending *PendingWrite) *PendingWrite {
	if pending == nil {
		return nil
	}
	out := *pending
	out.Outcome = *c.outcomePointer(&pending.Outcome)
	return &out
}

func (c *cloner) savedStep(step SavedStep) SavedStep {
	step.Before, step.After, step.Stored = c.object(step.Before), c.object(step.After), c.object(step.Stored)
	return step
}

func (c *cloner) savedFamily(family SavedFamily) SavedFamily {
	family.Before, family.After, family.Stored = c.object(family.Before), c.object(family.After), c.object(family.Stored)
	family.People = slices.Clone(family.People)
	return family
}

func (c *cloner) savedMerge(merge SavedMerge) SavedMerge {
	merge.Accepted = slices.Clone(merge.Accepted)
	if merge.Pending != nil {
		pending := c.mergePlan(*merge.Pending)
		merge.Pending = &pending
	}
	merge.Outcome = c.outcomePointer(merge.Outcome)
	merge.Diff = cloneEach(merge.Diff, func(diff RecordDiff) RecordDiff {
		diff.Changes = cloneEach(diff.Changes, c.object)
		return diff
	})
	return merge
}

func (c *cloner) mergePlan(plan MergePlan) MergePlan {
	plan.Survivor, plan.Other = c.object(plan.Survivor), c.object(plan.Other)
	plan.Incoming = cloneEach(plan.Incoming, func(entry MergeIncoming) MergeIncoming {
		entry.Record = c.object(entry.Record)
		entry.SurvivorPaths, entry.OtherPaths = slices.Clone(entry.SurvivorPaths), slices.Clone(entry.OtherPaths)
		return entry
	})
	plan.Discarded, plan.Blockers = slices.Clone(plan.Discarded), slices.Clone(plan.Blockers)
	plan.Arguments = c.object(plan.Arguments)
	plan.Media = clonePointer(plan.Media)
	plan.Vitals = slices.Clone(plan.Vitals)
	return plan
}

func cloneEach[T any](items []T, clone func(T) T) []T {
	if items == nil {
		return nil
	}
	out := make([]T, len(items))
	for i, item := range items {
		out[i] = clone(item)
	}
	return out
}

func clonePointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	out := *value
	return &out
}
