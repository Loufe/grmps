package reconcile

import (
	"errors"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// SavedStatus describes only atomically saved progress. A pending write may
// already have committed; check/apply resolves that against live data.
type SavedStatus struct {
	Limits            planmodel.PlanLimits     `json:"limits"`
	Work              planmodel.Work           `json:"work"`
	SavedProgress     bool                     `json:"saved_progress"`
	LiveChecked       bool                     `json:"live_checked"`
	Complete          bool                     `json:"complete"`
	NextPhase         SavedPhase               `json:"next_phase"`
	Completed         int                      `json:"completed"`
	Total             int                      `json:"total"`
	Remaining         int                      `json:"remaining"`
	RemainingByType   map[string]int           `json:"remaining_by_type"`
	FamiliesCompleted int                      `json:"families_completed"`
	FamiliesTotal     int                      `json:"families_total"`
	FamiliesReady     int                      `json:"families_ready"`
	MergesCompleted   int                      `json:"merges_completed"`
	MergesTotal       int                      `json:"merges_total"`
	Uploads           UploadStatus             `json:"uploads"`
	PendingNative     *planmodel.Outcome       `json:"pending_native,omitempty"`
	PendingTarget     *planmodel.PendingTarget `json:"pending_target,omitempty"`
	NextRecord        *NextRecord              `json:"next_record,omitempty"`
}

// SavedPhase is the next phase a saved plan's apply would run.
type SavedPhase string

const (
	PhaseRecoveryRequired SavedPhase = "recovery_required"
	PhaseOriginals        SavedPhase = "originals"
	PhaseFamilies         SavedPhase = "families"
	PhaseRecords          SavedPhase = "records"
	PhaseMerges           SavedPhase = "merges"
	PhaseComplete         SavedPhase = "complete"
)

type UploadStatus struct {
	Verified  int               `json:"verified"`
	Total     int               `json:"total"`
	Remaining int               `json:"remaining"`
	Uncertain []UncertainUpload `json:"uncertain"`
}

// UncertainUpload is an original sent without an established media handle.
type UncertainUpload struct {
	Placeholder string `json:"placeholder"`
}

type NextRecord struct {
	Step   int    `json:"step"`
	Type   string `json:"type"`
	Handle string `json:"handle"`
}

func Status(plan planmodel.Reconciliation) SavedStatus {
	uploads := UploadStatus{Total: len(plan.Uploads), Uncertain: []UncertainUpload{}}
	for _, upload := range plan.Uploads {
		if upload.Verified {
			uploads.Verified++
		}
		if upload.Sent && upload.Handle == "" {
			uploads.Uncertain = append(uploads.Uncertain, UncertainUpload{Placeholder: upload.Placeholder})
		}
	}
	uploads.Remaining = uploads.Total - uploads.Verified
	readyFamilies := 0
	if _, ready, _, err := orderReadyFamilies(plan); err == nil {
		for _, after := range ready[plan.FamiliesCompleted:] {
			if after <= plan.Completed {
				readyFamilies++
			}
		}
	}
	phase := PhaseComplete
	switch {
	case plan.Pending != nil || len(uploads.Uncertain) > 0:
		phase = PhaseRecoveryRequired
	case uploads.Verified < len(plan.Uploads):
		phase = PhaseOriginals
	case readyFamilies > 0:
		phase = PhaseFamilies
	case plan.Completed < len(plan.Steps):
		phase = PhaseRecords
	case plan.FamiliesCompleted < len(plan.Families):
		phase = PhaseFamilies
	case plan.MergesCompleted < len(plan.Merges):
		phase = PhaseMerges
	}
	remaining := map[string]int{}
	for _, step := range plan.Steps[plan.Completed:] {
		remaining[step.Type.Name]++
	}
	status := SavedStatus{
		Limits: plan.Limits, Work: plan.Work(), SavedProgress: true, Complete: phase == PhaseComplete, NextPhase: phase,
		Completed: plan.Completed, Total: len(plan.Steps), Remaining: len(plan.Steps) - plan.Completed, RemainingByType: remaining,
		FamiliesCompleted: plan.FamiliesCompleted, FamiliesTotal: len(plan.Families), FamiliesReady: readyFamilies,
		MergesCompleted: plan.MergesCompleted, MergesTotal: len(plan.Merges), Uploads: uploads,
	}
	if plan.Pending != nil {
		status.PendingNative, status.PendingTarget = &plan.Pending.Outcome, &plan.Pending.Target
	}
	if plan.Completed < len(plan.Steps) {
		step := plan.Steps[plan.Completed]
		status.NextRecord = &NextRecord{Step: plan.Completed + 1, Type: step.Type.Singular, Handle: step.After.Str("handle")}
	}
	return status
}

// reconciliationDiffs compares guarded originals with stored final records,
// including reciprocal person membership changes made by native family writes.
func reconciliationDiffs(before, after planmodel.Reconciliation) []planmodel.RecordDiff {
	originals := map[string]resource.Object{}
	finals := map[string]resource.Object{}
	kinds := map[string]resource.Type{}
	order := []string{}
	remember := func(kind resource.Type, record resource.Object, dest map[string]resource.Object) {
		if record == nil {
			return
		}
		key := kind.Name + "/" + record.Str("handle")
		if _, exists := kinds[key]; !exists {
			order = append(order, key)
			kinds[key] = kind
		}
		dest[key] = record
	}
	for _, guard := range before.Guards {
		remember(guard.Type, guard.Record, originals)
	}
	for i, step := range before.Steps {
		if i < before.Completed {
			remember(step.Type, step.Stored, originals)
		} else if step.Before != nil {
			remember(step.Type, step.Before, originals)
		}
	}
	for _, guard := range after.Guards {
		remember(guard.Type, guard.Record, finals)
	}
	for _, step := range after.Steps[:after.Completed] {
		remember(step.Type, step.Stored, finals)
	}
	for _, family := range after.Families[:after.FamiliesCompleted] {
		remember(resource.Families, family.Stored, finals)
	}
	for _, upload := range before.Uploads {
		if upload.Verified {
			remember(resource.Media, upload.Original, originals)
		}
	}
	for _, upload := range after.Uploads {
		if upload.Verified {
			remember(resource.Media, upload.Original, finals)
		}
	}
	unknown := map[string]bool{}
	// Native transactions include effects outside the original submitted records.
	for _, effect := range after.NativeEffects {
		if effect.Before == nil && effect.After == nil {
			continue
		}
		original := effect.Before
		for _, prior := range before.NativeEffects {
			if prior.Type == effect.Type && prior.Handle == effect.Handle {
				original = prior.After
				break
			}
		}
		key := effect.Type.Name + "/" + effect.Handle
		if _, exists := kinds[key]; !exists {
			order = append(order, key)
			kinds[key] = effect.Type
		}
		originals[key], finals[key] = original, effect.After
		unknown[key] = effect.Unknown
	}
	out := []planmodel.RecordDiff{}
	for _, key := range order {
		if final, known := finals[key]; known && (final != nil || originals[key] != nil) && len(resource.Changes(originals[key], final)) > 0 {
			diff := write.Diff(kinds[key], originals[key], final)
			diff.Uncertain = unknown[key]
			out = append(out, diff)
		}
	}
	for _, saved := range after.Merges[before.MergesCompleted:after.MergesCompleted] {
		out = append(out, saved.Diff...)
	}
	return out
}

// Progress is a plan's saved progress after apply or recover-media: the steps, families and merges done, the uploads and identities so far, the limits and, with --raw after apply, every stored record.
type Progress struct {
	Plan              string                               `json:"plan"`
	Completed         int                                  `json:"completed"`
	Total             int                                  `json:"total"`
	FamiliesCompleted int                                  `json:"families_completed"`
	FamiliesTotal     int                                  `json:"families_total"`
	MergesCompleted   int                                  `json:"merges_completed"`
	MergesTotal       int                                  `json:"merges_total"`
	Uploads           []planmodel.SavedUpload              `json:"uploads"`
	Results           map[string]planmodel.ResultReference `json:"results"`
	Limits            planmodel.PlanLimits                 `json:"limits"`
	Work              planmodel.Work                       `json:"work"`
	Records           []resource.Object                    `json:"records,omitzero"`
}

func Details(plan planmodel.Reconciliation, path string) Progress {
	return Progress{Plan: path, Completed: plan.Completed, Total: len(plan.Steps), FamiliesCompleted: plan.FamiliesCompleted, FamiliesTotal: len(plan.Families), MergesCompleted: plan.MergesCompleted, MergesTotal: len(plan.Merges), Uploads: plan.Uploads, Results: plan.Results, Limits: plan.Limits, Work: plan.Work()}
}

// ApplyFailure is a stopped apply's details: the plan's saved status, the details of the failure that stopped it and, with --raw, the saved plan itself.
type ApplyFailure struct {
	Plan string `json:"plan"`
	SavedStatus
	Failure   any                       `json:"failure,omitempty"`
	SavedPlan *planmodel.Reconciliation `json:"saved_plan,omitempty"`
}

// reconciliationFailure reports a stopped apply: the plan's saved status, the failure's details, and every change the plan's progress or the failure retained.
func reconciliationFailure(before, plan planmodel.Reconciliation, path string, full bool, outcome planmodel.Outcome, err error) *write.OutcomeError {
	value := ApplyFailure{Plan: path, SavedStatus: Status(plan)}
	if full {
		value.SavedPlan = &plan
	}
	diffs := reconciliationDiffs(before, plan)
	complete := outcome.DiffComplete == nil || *outcome.DiffComplete
	var failure *write.OutcomeError
	if errors.As(err, &failure) {
		value.Failure = failure.Details
		if failure.Result.DiffComplete != nil && !*failure.Result.DiffComplete {
			complete = false
		}
		// A nested failure may retain changes whose progress was never checkpointed.
		seen := make(map[string]bool, len(diffs))
		for _, diff := range diffs {
			seen[diff.Type+"/"+diff.Handle] = true
		}
		for _, diff := range failure.Diff {
			if key := diff.Type + "/" + diff.Handle; !seen[key] {
				diffs = append(diffs, diff)
				seen[key] = true
			}
		}
	}
	if outcome.DiffComplete == nil && outcome.Outcome == planmodel.Uncertain {
		complete = false
	}
	outcome.DiffComplete = &complete
	return &write.OutcomeError{Result: outcome, Diff: diffs, Details: value, Err: err}
}

// ApplyPreview is a plan's remaining writes and saved progress, as prepare and apply --dry-run print it. Ready is false when the plan exceeds its limits.
type ApplyPreview struct {
	write.StepsPreview
	Plan      string                               `json:"plan,omitempty"`
	Ready     *bool                                `json:"ready,omitempty"`
	Completed int                                  `json:"completed"`
	Total     int                                  `json:"total"`
	Families  []planmodel.SavedFamily              `json:"families"`
	Uploads   []planmodel.SavedUpload              `json:"uploads"`
	Merges    []planmodel.MergeSummary             `json:"merges"`
	Results   map[string]planmodel.ResultReference `json:"results"`
	Limits    planmodel.PlanLimits                 `json:"limits"`
	Work      planmodel.Work                       `json:"work"`
}

// Preview describes the plan's remaining writes without contacting the server.
func Preview(plan planmodel.Reconciliation) (ApplyPreview, error) {
	steps := []write.Step{}
	for _, step := range plan.Steps[plan.Completed:] {
		steps = append(steps, write.Step{Type: step.Type, Before: step.Before, After: step.After, Ref: step.Ref})
	}
	planned, err := write.Preview(steps)
	if err != nil {
		return ApplyPreview{}, err
	}
	return ApplyPreview{StepsPreview: planned, Completed: plan.Completed, Total: len(plan.Steps), Families: plan.Families, Uploads: plan.Uploads, Merges: plan.MergeSummary(), Results: plan.Results, Limits: plan.Limits, Work: plan.Work()}, nil
}

// NotReady marks a preview whose plan its limits refuse.
func (p *ApplyPreview) NotReady() {
	ready := false
	p.Ready = &ready
}
