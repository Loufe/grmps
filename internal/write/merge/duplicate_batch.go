package merge

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

const MaxDuplicateBatchChanges = 25

type DeferredDuplicate struct {
	Record resource.RecordRef `json:"record"`
	Reason string             `json:"reason"`
}

type DuplicateBatch struct {
	Survivor           resource.RecordRef  `json:"survivor"`
	MaxRecordChanges   int                 `json:"max_record_changes"`
	GroupRecordChanges *int                `json:"group_record_changes,omitempty"`
	Deferred           []DeferredDuplicate `json:"deferred"`
	Preview            *DuplicatePreview   `json:"preview,omitempty"`
	Group              []string            `json:"-"`
}

// PlanDuplicateBatch previews one audit group under a stable read boundary.
// Prefer cheaper pairs while recomputing shared note costs for each trial.
func PlanDuplicateBatch(ctx context.Context, client *gramps.Client, options DuplicateOptions, limit int) (DuplicateBatch, error) {
	if len(options.Groups) != 1 || limit < 1 || limit > MaxDuplicateBatchChanges {
		return DuplicateBatch{}, fault.InvalidInput(errors.New("select one duplicate group and a limit between 1 and 25 record changes"))
	}
	before, err := resource.TransactionBoundary(ctx, client)
	if err != nil {
		return DuplicateBatch{}, err
	}
	lookup := resource.NewLookup(client)
	full, err := prepareDuplicateMerges(ctx, client, lookup, options.Kind, options.Groups, options.Labels, options.Survivors, false)
	if err != nil {
		return DuplicateBatch{}, err
	}
	batch, err := sizeDuplicateBatch(ctx, lookup, full, limit)
	if err != nil {
		return DuplicateBatch{}, err
	}
	after, err := resource.TransactionBoundary(ctx, client)
	if err != nil {
		return DuplicateBatch{}, err
	}
	if before != after {
		return DuplicateBatch{}, resource.BoundaryConflict("duplicate batch planning", before, after)
	}
	return batch, nil
}

func sizeDuplicateBatch(ctx context.Context, lookup *resource.Lookup, full DuplicatePlan, limit int) (DuplicateBatch, error) {
	group := full.Groups[0]
	batch := DuplicateBatch{Survivor: resource.RefOf(full.Type, group.Survivor), MaxRecordChanges: limit, Deferred: []DeferredDuplicate{}}
	if len(group.Blockers) > 0 {
		for _, other := range group.Others {
			batch.deferMember(full, other, strings.Join(group.Blockers, ". "))
		}
		return batch, nil
	}
	batch.GroupRecordChanges = &group.RecordChanges
	type rankedPair struct{ index, changes int }
	order := []rankedPair{}
	for index, pair := range group.Merges {
		if reason := duplicateDeferral(pair.Blockers, pair.Discarded); reason != "" {
			batch.deferMember(full, pair.Other, reason)
			continue
		}
		single, err := duplicateSubset(ctx, lookup, full.Type, group, []int{index})
		if err != nil {
			return DuplicateBatch{}, err
		}
		order = append(order, rankedPair{index, single.RecordChanges})
	}
	slices.SortStableFunc(order, func(a, b rankedPair) int {
		return a.changes - b.changes
	})
	selected := []int{}
	var chosen DuplicateGroup
	for _, ranked := range order {
		index := ranked.index
		at, _ := slices.BinarySearch(selected, index)
		trial := slices.Insert(slices.Clone(selected), at, index)
		candidate, err := duplicateSubset(ctx, lookup, full.Type, group, trial)
		if err != nil {
			return DuplicateBatch{}, err
		}
		if candidate.RecordChanges > limit {
			batch.deferMember(full, group.Merges[index].Other, "adding this merge would exceed the record-change budget")
			continue
		}
		selected, chosen = trial, candidate
	}
	if len(selected) == 0 {
		return batch, nil
	}
	if err := batch.setPreview(full, chosen); err != nil {
		return DuplicateBatch{}, err
	}
	return batch, nil
}

func duplicateDeferral(blockers, discarded []string) string {
	if len(blockers) > 0 {
		return strings.Join(blockers, ". ")
	}
	if len(discarded) > 0 {
		return "would discard " + strings.Join(discarded, ", ")
	}
	return ""
}

func (batch *DuplicateBatch) deferMember(plan DuplicatePlan, record resource.Object, reason string) {
	batch.Deferred = append(batch.Deferred, DeferredDuplicate{Record: resource.RefOf(plan.Type, record), Reason: reason})
}

func duplicateSubset(ctx context.Context, lookup *resource.Lookup, kind resource.Type, full DuplicateGroup, selected []int) (DuplicateGroup, error) {
	group := DuplicateGroup{Key: full.Key, Survivor: full.Survivor, Others: []resource.Object{}, Merges: full.Merges[:0:0], Notes: []DuplicateNoteMerge{}, Blockers: []string{}}
	for _, index := range selected {
		pair := full.Merges[index]
		group.Merges = append(group.Merges, pair)
		group.Others = append(group.Others, pair.Other)
		group.RecordChanges += pair.RecordChanges()
	}
	if kind == resource.Notes {
		return group, nil
	}
	notes, changes, err := duplicateNoteMerges(ctx, lookup, kind, append([]resource.Object{full.Survivor}, group.Others...))
	group.Notes = notes
	group.RecordChanges += changes
	return group, err
}

func (batch *DuplicateBatch) setPreview(plan DuplicatePlan, group DuplicateGroup) error {
	survivor := batch.Survivor.Handle
	members := []string{survivor}
	for _, other := range group.Others {
		members = append(members, other.Str("handle"))
	}
	plan.Selection = []DuplicateSelection{{Members: members, Survivor: survivor}}
	plan.Groups = []DuplicateGroup{group}
	if err := plan.Validate(nil); err != nil {
		return err
	}
	hash, err := plan.ReviewHash()
	if err != nil {
		return err
	}
	preview := (duplicateReview{DuplicatePlan: plan}).preview(hash)
	batch.Preview = &preview
	for _, handle := range members {
		batch.Group = append(batch.Group, "handle:"+handle)
	}
	return nil
}
