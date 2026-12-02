package planmodel

import (
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/resource"
)

// MergeIncoming is a record besides the candidates that a merge commits, with
// the paths that reference the removed record and will reference the survivor.
// A family merge's chosen parent may have none.
type MergeIncoming struct {
	Type   resource.Type   `json:"type"`
	Record resource.Object `json:"record"`
	Paths  []string        `json:"paths"`
}

// MergePlan reviews merging Other into Survivor. Incoming holds every other
// record the merge commits; VitalShifts the birth and death selections an
// event merge changes; HomePerson is set when the removed person is the home
// person, which the merge moves to the survivor.
type MergePlan struct {
	Type        resource.Type         `json:"type"`
	Server      string                `json:"server"`
	Tree        string                `json:"tree"`
	Survivor    resource.Object       `json:"survivor"`
	Other       resource.Object       `json:"other"`
	Incoming    []MergeIncoming       `json:"incoming"`
	Discarded   []string              `json:"discarded_fields"`
	Blockers    []string              `json:"blockers"`
	Arguments   resource.Object       `json:"arguments"`
	Media       *fileinput.FileDigest `json:"media,omitempty"`
	Vitals      []MergeVital          `json:"vital_selections,omitempty"`
	VitalShifts []MergeVitalShift     `json:"vital_shifts,omitempty"`
	HomePerson  bool                  `json:"home_person,omitempty"`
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
			return fault.InvalidInput(fmt.Errorf("merge would discard nonempty field %s; preserve it first or explicitly supply --accept-discard %s", plan.Type.Kind().FieldLabel(field), field))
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

// MergeVitalShift is a person referencing a removed event whose birth or death selection index the merge changes, because it removes an equivalent reference before the selected one or the selected one itself.
type MergeVitalShift struct {
	resource.RecordRef
	Field string `json:"field"`
	From  int    `json:"from"`
	To    int    `json:"to"`
}

// MergeRecordChanges counts the records a merge changes: the survivor, the
// removed record and the committed other records.
func MergeRecordChanges(committed int) int { return 2 + committed }

// RecordChanges counts the records the merge changes.
func (plan MergePlan) RecordChanges() int { return MergeRecordChanges(len(plan.Incoming)) }

// Reviewed checks a fresh review against the saved discards and change bound.
func (saved SavedMerge) Reviewed(review MergePlan) error {
	if len(review.Blockers) > 0 {
		return fault.StaleReview(fmt.Errorf("merging %s into %s is now blocked: %v", saved.OtherID, saved.SurvivorID, review.Blockers))
	}
	if changes := review.RecordChanges(); changes > saved.RecordChanges {
		return fault.StaleReview(fmt.Errorf("merging %s into %s now changes %d records, more than the reviewed %d; prepare a new plan", saved.OtherID, saved.SurvivorID, changes, saved.RecordChanges))
	}
	for _, field := range review.Discarded {
		if !slices.Contains(saved.Accepted, field) {
			return fault.StaleReview(fmt.Errorf("merging %s into %s would now discard unreviewed field %s", saved.OtherID, saved.SurvivorID, review.Type.Kind().FieldLabel(field)))
		}
	}
	return nil
}
