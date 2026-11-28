package planmodel

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

// PlanLimits bounds the entire saved plan, including its completed prefix.
// Zero leaves that dimension unbounded. Invocation limits can only tighten it.
type PlanLimits struct {
	MaxRecordChanges int `json:"max_record_changes"`
	MaxImageUploads  int `json:"max_image_uploads"`
}

func (limits PlanLimits) Validate() error {
	if limits.MaxRecordChanges < 0 || limits.MaxImageUploads < 0 {
		return fault.InvalidInput(errors.New("--max-record-changes and --max-image-uploads must be nonnegative (0 means unbounded)"))
	}
	return nil
}

func (limits PlanLimits) Tighten(other PlanLimits) PlanLimits {
	bound := func(a, b int) int {
		if a == 0 {
			return b
		}
		if b == 0 {
			return a
		}
		return min(a, b)
	}
	return PlanLimits{MaxRecordChanges: bound(limits.MaxRecordChanges, other.MaxRecordChanges), MaxImageUploads: bound(limits.MaxImageUploads, other.MaxImageUploads)}
}

func ChangesEventPrimaries(step SavedStep) bool {
	if step.Type != resource.Events || step.Before == nil {
		return false
	}
	before, after := step.Before.Str("type"), step.After.Str("type")
	return before != after && (before == "Birth" || before == "Death" || after == "Birth" || after == "Death")
}

// FamilyRecordChanges bounds one family write including native member updates.
func FamilyRecordChanges(before, after resource.Object) int {
	changed := map[string]bool{}
	for _, field := range []string{"father_handle", "mother_handle"} {
		old, next := before.Str(field), after.Str(field)
		if old != next {
			changed[old], changed[next] = true, true
		}
	}
	oldChildren, nextChildren := map[string]bool{}, map[string]bool{}
	for _, handle := range resource.ChildHandles(before) {
		oldChildren[handle] = true
	}
	for _, handle := range resource.ChildHandles(after) {
		nextChildren[handle] = true
		if !oldChildren[handle] {
			changed[handle] = true
		}
	}
	for handle := range oldChildren {
		if !nextChildren[handle] {
			changed[handle] = true
		}
	}
	delete(changed, "")
	return 1 + len(changed)
}

// Work bounds a plan's native record changes and counts its image uploads,
// including its completed work.
type Work struct {
	RecordChanges int `json:"record_changes"`
	ImageUploads  int `json:"image_uploads"`
}

func (plan Reconciliation) Work() Work {
	work := Work{RecordChanges: len(plan.Uploads)}
	for _, upload := range plan.Uploads {
		if strings.HasPrefix(upload.MIME, "image/") {
			work.ImageUploads++
		}
	}
	for _, step := range plan.Steps {
		switch {
		case step.Type == resource.Families:
			work.RecordChanges += FamilyRecordChanges(step.Before, step.After)
		case ChangesEventPrimaries(step):
			work.RecordChanges += step.RecordChanges
		default:
			work.RecordChanges++
		}
	}
	for _, family := range plan.Families {
		work.RecordChanges += FamilyRecordChanges(family.Before, family.After)
	}
	for _, merge := range plan.Merges {
		work.RecordChanges += merge.RecordChanges
	}
	return work
}

func (limits PlanLimits) Check(plan Reconciliation) error {
	if err := limits.Validate(); err != nil {
		return err
	}
	work := plan.Work()
	if count := work.RecordChanges; limits.MaxRecordChanges > 0 && count > limits.MaxRecordChanges {
		return fault.InvalidInput(fmt.Errorf("plan may change up to %d records, exceeding --max-record-changes %d; limits include completed work and reciprocal writes; prepare a smaller plan", count, limits.MaxRecordChanges))
	}
	if count := work.ImageUploads; limits.MaxImageUploads > 0 && count > limits.MaxImageUploads {
		return fault.InvalidInput(fmt.Errorf("plan requires %d image uploads, exceeding --max-image-uploads %d; limits include completed uploads; prepare a smaller plan", count, limits.MaxImageUploads))
	}
	return nil
}
