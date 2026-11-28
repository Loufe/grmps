package planmodel

import (
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/resource"
)

type MergeIncoming struct {
	Type          resource.Type   `json:"type"`
	Record        resource.Object `json:"record"`
	SurvivorPaths []string        `json:"survivor_paths"`
	OtherPaths    []string        `json:"other_paths"`
}
type MergePlan struct {
	Type      resource.Type         `json:"type"`
	Server    string                `json:"server"`
	Tree      string                `json:"tree"`
	Survivor  resource.Object       `json:"survivor"`
	Other     resource.Object       `json:"other"`
	Incoming  []MergeIncoming       `json:"incoming"`
	Discarded []string              `json:"discarded_fields"`
	Blockers  []string              `json:"blockers"`
	Arguments resource.Object       `json:"arguments"`
	Media     *fileinput.FileDigest `json:"media,omitempty"`
	Vitals    []MergeVital          `json:"vital_selections,omitempty"`
}

func (plan MergePlan) ReviewHash() (string, error) { return Hash(plan) }
func (plan MergePlan) ValidateDiscard(accepted []string) error {
	if len(plan.Blockers) > 0 {
		return fault.InvalidInput(fmt.Errorf("merge blocked: %v", plan.Blockers))
	}
	for _, field := range accepted {
		if !slices.Contains(plan.Discarded, field) {
			return fault.InvalidInput(fmt.Errorf("--accept-discard %s is not a discarded field in this review", field))
		}
	}
	for _, field := range plan.Discarded {
		if !slices.Contains(accepted, field) {
			return fault.InvalidInput(fmt.Errorf("merge would discard nonempty field %s; preserve it first or explicitly supply --accept-discard %s", field, field))
		}
	}
	return nil
}

// MergeVital compares selections by event handle, never by their local indexes.
// A conflicting other selection remains an explicitly reviewed discard.
type MergeVital struct {
	Field          string `json:"field"`
	SurvivorHandle string `json:"survivor_handle"`
	OtherHandle    string `json:"other_handle"`
	ChosenHandle   string `json:"chosen_handle"`
	ChosenFrom     string `json:"chosen_from"`
	Conflict       bool   `json:"conflict"`
}

// MergeRecordChanges counts the survivor, the removed record and every
// incoming record the native merge redirects.
func MergeRecordChanges(review MergePlan) int {
	count := 2
	for _, entry := range review.Incoming {
		if handle := entry.Record.Str("handle"); entry.Type != review.Type || handle != review.Survivor.Str("handle") && handle != review.Other.Str("handle") {
			count++
		}
	}
	return count
}

// Reviewed checks a fresh review against the saved discards and change bound.
func (saved SavedMerge) Reviewed(review MergePlan) error {
	if len(review.Blockers) > 0 {
		return fault.StaleReview(fmt.Errorf("merging %s into %s is now blocked: %v", saved.OtherID, saved.SurvivorID, review.Blockers))
	}
	if changes := MergeRecordChanges(review); changes > saved.RecordChanges {
		return fault.StaleReview(fmt.Errorf("merging %s into %s now changes %d records, more than the reviewed %d; prepare a new plan", saved.OtherID, saved.SurvivorID, changes, saved.RecordChanges))
	}
	for _, field := range review.Discarded {
		if !slices.Contains(saved.Accepted, field) {
			return fault.StaleReview(fmt.Errorf("merging %s into %s would now discard unreviewed field %s", saved.OtherID, saved.SurvivorID, field))
		}
	}
	return nil
}
