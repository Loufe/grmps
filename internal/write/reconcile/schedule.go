package reconcile

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// orderIndependentNotes retains the completed prefix and every saved snapshot,
// handle and mapping. Only new notes with no possible record dependencies move;
// other pending steps retain their relative order.
func orderIndependentNotes(plan planmodel.Reconciliation) (planmodel.Reconciliation, int) {
	notes, others := []planmodel.SavedStep{}, []planmodel.SavedStep{}
	for _, step := range plan.Steps[plan.Completed:] {
		if independentNote(step) {
			notes = append(notes, step)
		} else {
			others = append(others, step)
		}
	}
	if len(notes) == 0 {
		return plan, 0
	}
	ordered := append(slices.Clone(plan.Steps[:plan.Completed]), notes...)
	ordered = append(ordered, others...)
	changed := false
	for i := plan.Completed; i < len(ordered); i++ {
		if ordered[i].Type != plan.Steps[i].Type || ordered[i].After.Str("handle") != plan.Steps[i].After.Str("handle") {
			changed = true
			break
		}
	}
	if !changed {
		return plan, 0
	}
	plan.Steps = ordered
	return plan, len(notes)
}

func independentNote(step planmodel.SavedStep) bool {
	if step.Type != resource.Notes || step.Before != nil {
		return false
	}
	// Unknown fields may contain future reference types; leave them in place.
	for field := range step.After {
		if !slices.Contains([]string{"_class", "handle", "gramps_id", "change", "private", "format", "type", "tag_list", "text"}, field) {
			return false
		}
	}
	if !emptyNoteList(step.After["tag_list"]) {
		return false
	}
	text := step.After.Obj("text")
	for field := range text {
		if field != "string" && field != "tags" {
			return false
		}
	}
	return text != nil && emptyNoteList(text["tags"])
}

func emptyNoteList(value any) bool {
	switch list := value.(type) {
	case nil:
		return true
	case []any:
		return len(list) == 0
	case []string:
		return len(list) == 0
	default:
		return false
	}
}

// Batching counts how apply groups the remaining writes: creations batched per transaction, batches of one, creations sent alone and sequential updates.
type Batching struct {
	BatchSize           int `json:"batch_size"`
	CreateBatches       int `json:"create_batches"`
	BatchedRecords      int `json:"batched_records"`
	SingleRecordBatches int `json:"single_record_batches"`
	IndividualCreates   int `json:"individual_creates"`
	Updates             int `json:"updates"`
}

// reconciliationBatching describes the same groups used by apply, so a dry run
// exposes singleton creations and sequential updates before execution.
func reconciliationBatching(plan planmodel.Reconciliation, batchSize int, familyReadyAfter []int) Batching {
	batches, records, singletons, individual, updates := 0, 0, 0, 0, 0
	for i := plan.Completed; i < len(plan.Steps); {
		step := plan.Steps[i]
		if batchSize > 1 && batchableCreate(step) {
			end := reconciliationBatchEnd(plan, i, batchSize, familyReadyAfter)
			batches++
			records += end - i
			if end-i == 1 {
				singletons++
			}
			i = end
		} else {
			if step.Before == nil {
				individual++
			} else {
				updates++
			}
			i++
		}
	}
	return Batching{BatchSize: batchSize, CreateBatches: batches, BatchedRecords: records, SingleRecordBatches: singletons, IndividualCreates: individual, Updates: updates}
}

// orderReadyFamilies retains the completed prefix and schedules pending family
// writes after all their record prerequisites. In particular, participants must
// have no pending ordinary write: reciprocal side effects then update only
// completed snapshots/guards, never invalidate a future person's Before/After.
func orderReadyFamilies(plan planmodel.Reconciliation) (planmodel.Reconciliation, []int, bool, error) {
	positions := map[string]int{}
	guards := map[string]bool{}
	for i, step := range plan.Steps {
		positions[step.Type.Name+"/"+step.After.Str("handle")] = i + 1
	}
	for _, guard := range plan.Guards {
		guards[guard.Type.Name+"/"+guard.Record.Str("handle")] = true
	}
	type scheduled struct {
		family       planmodel.SavedFamily
		after, index int
	}
	pending := []scheduled{}
	ready := make([]int, len(plan.Families))
	for i, family := range plan.Families {
		if i < plan.FamiliesCompleted {
			continue
		}
		after := 0
		require := func(kind, handle string, snapshot bool) error {
			key := kind + "/" + handle
			if pos, exists := positions[key]; exists {
				after = max(after, pos)
			} else if snapshot && !guards[key] {
				return fmt.Errorf("family participant %s has no planned write or guarded snapshot", key)
			}
			return nil
		}
		if err := require("families", family.After.Str("handle"), true); err != nil {
			return plan, nil, false, err
		}
		for _, person := range family.People {
			if err := require("people", person.Handle, true); err != nil {
				return plan, nil, false, err
			}
		}
		// ChildRef evidence can depend on a later note/citation even when every
		// person and the family shell are already stored.
		if err := resource.VisitReferences(family.After, resource.Type{}, func(kind resource.Type, handle string) error {
			return require(kind.Name, handle, false)
		}); err != nil {
			return plan, nil, false, err
		}
		pending = append(pending, scheduled{family: family, after: after, index: i})
	}
	slices.SortStableFunc(pending, func(a, b scheduled) int { return cmp.Compare(a.after, b.after) })
	families := slices.Clone(plan.Families)
	changed := false
	for i, item := range pending {
		index := plan.FamiliesCompleted + i
		families[index], ready[index] = item.family, item.after
		changed = changed || index != item.index
	}
	plan.Families = families
	return plan, ready, changed, nil
}

// Families with members can change already stored person snapshots. Those
// writes retain their individual, reciprocal verification path.
func batchableCreate(step planmodel.SavedStep) bool {
	return step.Before == nil && (step.Type != resource.Families || step.After.Str("father_handle") == "" && step.After.Str("mother_handle") == "" && len(resource.List(step.After["child_ref_list"])) == 0)
}

func createBatchEnd(steps []planmodel.SavedStep, start, batchSize int) int {
	end := start + 1
	for end < len(steps) && end-start < batchSize && batchableCreate(steps[end]) {
		end++
	}
	return end
}

// End a batch at the next family prerequisite so unrelated creations cannot
// postpone linking an otherwise complete branch until the batch limit.
func reconciliationBatchEnd(plan planmodel.Reconciliation, start, batchSize int, familyReadyAfter []int) int {
	end := createBatchEnd(plan.Steps, start, batchSize)
	for _, after := range familyReadyAfter[plan.FamiliesCompleted:] {
		if after > start && after < end {
			end = after
		}
	}
	return end
}
