package reconcile

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// schedulePendingSteps is shared by preview and apply. Recovery keeps the
// saved targets in place until the interrupted invocation has been resolved.
func schedulePendingSteps(plan planmodel.Reconciliation, batchSize int, recovering bool) (planmodel.Reconciliation, []int, int, bool, error) {
	plan, ready, changed, err := orderReadyFamilies(plan)
	if err != nil || batchSize <= 1 || recovering || plan.MergesStarted() {
		return plan, ready, 0, changed, err
	}
	batches := func(plan planmodel.Reconciliation, ready []int) int {
		return reconciliationBatching(plan, batchSize, ready).CreateBatches
	}
	originalCount := batches(plan, ready)
	withNotes, notes := orderIndependentNotes(plan)
	if notes > 0 {
		candidate, candidateReady, _, err := orderReadyFamilies(withNotes)
		if err != nil {
			return plan, nil, 0, false, err
		}
		if batches(candidate, candidateReady) <= originalCount {
			plan, ready, changed = candidate, candidateReady, true
		} else {
			notes = 0
		}
	}
	count := batches(plan, ready)
	for _, reverse := range []bool{false, true} {
		candidate, moved := groupMediaUpdates(plan, ready, reverse)
		if !moved {
			continue
		}
		candidate, candidateReady, _, err := orderReadyFamilies(candidate)
		if err != nil {
			return plan, nil, 0, false, err
		}
		if next := batches(candidate, candidateReady); next < count {
			plan, ready, count, changed = candidate, candidateReady, next, true
		}
	}
	return plan, ready, notes, changed, nil
}

// groupMediaUpdates moves metadata updates past consecutive creations that
// share no references with them. Scanning backwards moves the edits earlier.
// Windows end at family checkpoints, other updates and reciprocal creates.
func groupMediaUpdates(plan planmodel.Reconciliation, ready []int, reverse bool) (planmodel.Reconciliation, bool) {
	uploadEdits := pendingUploadEdits(plan)
	barriers := map[int]bool{}
	for _, after := range ready[plan.FamiliesCompleted:] {
		barriers[after] = true
	}
	pending := slices.Clone(plan.Steps[plan.Completed:])
	offset := plan.Completed
	if reverse {
		slices.Reverse(pending)
		offset = len(plan.Steps)
	}
	ordered := make([]planmodel.SavedStep, 0, len(pending))
	edits := []planmodel.SavedStep{}
	handles := map[string]bool{}
	type recordKey struct {
		kind resource.Type
		ref  string
	}
	references := map[recordKey]bool{}
	flush := func() {
		ordered = append(ordered, edits...)
		edits = edits[:0]
		clear(handles)
		clear(references)
	}
	moved := false
	for i, step := range pending {
		boundary := offset + i
		if reverse {
			boundary = offset - i
		}
		if barriers[boundary] {
			flush()
		}
		handle := step.After.Str("handle")
		switch {
		case step.Type == resource.Media && (step.Before != nil || uploadEdits[handle]):
			edits = append(edits, step)
			handles[handle] = true
			for _, snapshot := range []resource.Object{step.Before, step.After} {
				if err := resource.VisitReferences(snapshot, resource.Type{}, func(kind resource.Type, ref string) error {
					references[recordKey{kind, ref}] = true
					return nil
				}); err != nil {
					return plan, false
				}
			}
		case batchableCreate(step):
			if references[recordKey{step.Type, handle}] || referencesMedia(step.After, handles) {
				flush()
			}
			moved = moved || len(edits) > 0
			ordered = append(ordered, step)
		default:
			flush()
			ordered = append(ordered, step)
		}
	}
	flush()
	if moved {
		if reverse {
			slices.Reverse(ordered)
		}
		plan.Steps = append(slices.Clone(plan.Steps[:plan.Completed]), ordered...)
	}
	return plan, moved
}

func referencesMedia(record resource.Object, handles map[string]bool) bool {
	if len(handles) == 0 {
		return false
	}
	referenced := false
	err := resource.VisitReferences(record, resource.Type{}, func(kind resource.Type, ref string) error {
		referenced = referenced || kind == resource.Media && handles[ref]
		return nil
	})
	return referenced || err != nil
}

// An upload's metadata step looks like a create until the upload is bound.
// Both preview and apply count it as an update, since uploads run first.
func pendingUploadEdits(plan planmodel.Reconciliation) map[string]bool {
	edits := map[string]bool{}
	for _, upload := range plan.Uploads {
		if !upload.Verified {
			edits[upload.Placeholder] = true
		}
	}
	return edits
}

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
	if edits := pendingUploadEdits(plan); len(edits) > 0 {
		plan.Steps = slices.Clone(plan.Steps)
		for i := plan.Completed; i < len(plan.Steps); i++ {
			step := &plan.Steps[i]
			if step.Type == resource.Media && edits[step.After.Str("handle")] {
				// Only the presence of Before matters for batching.
				step.Before = step.After
			}
		}
	}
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
