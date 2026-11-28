package write

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// Step creates a record (Before is nil) or replaces it. The same steps drive
// previews and execution.
type Step struct {
	Type          resource.Type
	Before, After resource.Object
	Ref           string // the record as the user named it, e.g. person:I0001
}

// Create plans a new record with a handle chosen here, so an uncertain
// response can be checked by handle instead of retried into a duplicate.
func Create(t resource.Type, record resource.Object) (Step, error) {
	record = maps.Clone(record)
	if record.Str("handle") == "" {
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return Step{}, fmt.Errorf("generate a record handle: %w", err)
		}
		record["handle"] = hex.EncodeToString(random[:])
	}
	return Step{Type: t, After: record}, nil
}

// editStep plans an update of before by applying edit, when given, to a deep
// copy; before itself is never modified.
func editStep(kind resource.Type, ref string, before resource.Object, edit func(after resource.Object) error) (Step, error) {
	after, err := resource.Clone(before)
	if err != nil {
		return Step{}, err
	}
	if edit != nil {
		if err := edit(after); err != nil {
			return Step{}, err
		}
	}
	return Step{Type: kind, Before: before, After: after, Ref: ref}, nil
}

func (s Step) changed() bool { return len(resource.Changes(s.Before, s.After)) > 0 }

// StepEdits accumulates every edit to one record into a single update step,
// keyed by record type and handle in first-edit order.
type StepEdits struct {
	steps    []Step
	byRecord map[string]int
}

// Apply runs edit on the accumulated update step for the record, creating
// that step from before on first use.
func (e *StepEdits) Apply(kind resource.Type, ref string, before resource.Object, edit func(after resource.Object) error) error {
	key := kind.Name + "/" + before.Str("handle")
	i, found := e.byRecord[key]
	if !found {
		step, err := editStep(kind, ref, before, nil)
		if err != nil {
			return err
		}
		if e.byRecord == nil {
			e.byRecord = map[string]int{}
		}
		i = len(e.steps)
		e.byRecord[key] = i
		e.steps = append(e.steps, step)
	}
	return edit(e.steps[i].After)
}

// Steps returns every accumulated step in first-edit order.
func (e *StepEdits) Steps() []Step {
	if e.steps == nil {
		return []Step{}
	}
	return e.steps
}

// changed returns the accumulated steps that change their record.
func (e *StepEdits) changed() []Step {
	changed := []Step{}
	for _, step := range e.steps {
		if step.changed() {
			changed = append(changed, step)
		}
	}
	return changed
}

func (s Step) action() string {
	if s.Before == nil {
		return "create"
	}
	return "update"
}

func (s Step) label() string {
	ref := s.Ref
	if ref == "" {
		ref = s.Type.Singular
		if id := s.After.Str("gramps_id"); id != "" {
			ref += " " + id
		}
	}
	return fmt.Sprintf("%s %s (handle %s)", s.action(), ref, s.After.Str("handle"))
}

// StepsPreview is a dry run's planned steps. ReviewHash and Record are set when the steps were reviewed.
type StepsPreview struct {
	PreviewHead
	Steps  []StepPreview   `json:"steps"`
	Record resource.Object `json:"record,omitzero"`
}

// StepPreview is one planned step: its record's field changes, the record as the user named it and, for a person update, the vital selections the write keeps.
type StepPreview struct {
	planmodel.RecordDiff
	Target           string            `json:"target,omitempty"`
	PersonInvariants *PersonInvariants `json:"person_invariants,omitempty"`
}

// PersonInvariants reports the vital selections a person write preserves. The complete event reference list appears only when the write changes event references or vital indexes; otherwise EventReferences records that it is unchanged.
type PersonInvariants struct {
	BirthRefIndex   any              `json:"birth_ref_index"`
	DeathRefIndex   any              `json:"death_ref_index"`
	EventRefList    any              `json:"event_ref_list,omitempty"`
	EventReferences *EventReferences `json:"event_references,omitempty"`
}

// EventReferences counts a person's event references a write leaves unchanged.
type EventReferences struct {
	Count     int  `json:"count"`
	Unchanged bool `json:"unchanged"`
}

// Preview describes every step's field changes without writing.
func Preview(steps []Step) (StepsPreview, error) {
	preview := StepsPreview{PreviewHead: PreviewHead{DryRun: true}, Steps: []StepPreview{}}
	for _, step := range steps {
		after, err := resource.Clone(step.After)
		if err != nil {
			return StepsPreview{}, err
		}
		item := StepPreview{RecordDiff: planmodel.RecordDiff{RecordRef: resource.RefOf(step.Type, after), Action: step.action(), Changes: resource.Changes(step.Before, after)}, Target: step.Ref}
		if step.Type == resource.People && step.Before != nil {
			item.PersonInvariants = personInvariants(after, item.Changes)
		}
		preview.Steps = append(preview.Steps, item)
	}
	return preview, nil
}

func personInvariants(after resource.Object, changes []resource.Object) *PersonInvariants {
	value := &PersonInvariants{BirthRefIndex: after["birth_ref_index"], DeathRefIndex: after["death_ref_index"]}
	for _, change := range changes {
		switch change.Str("field") {
		case "event_ref_list", "birth_ref_index", "death_ref_index":
			value.EventRefList = after["event_ref_list"]
			return value
		}
	}
	value.EventReferences = &EventReferences{Count: len(resource.List(after["event_ref_list"])), Unchanged: true}
	return value
}
