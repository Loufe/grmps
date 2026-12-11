package reconcile

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/output"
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

	Results map[string]planmodel.ResultReference `json:"results,omitempty"`
}

func (r SavedStatus) RenderText(p *output.Layout) {
	p.Fields(output.Field("Next phase", strings.ReplaceAll(string(r.NextPhase), "_", " ")),
		output.Field("Complete", r.Complete), output.Field("Live checked", r.LiveChecked))
	renderProgress(p, r.Completed, r.Total, r.FamiliesCompleted, r.FamiliesTotal, r.MergesCompleted, r.MergesTotal)
	p.Fields(output.Field("Originals verified", progressCount(r.Uploads.Verified, r.Uploads.Total)))
	if r.NextRecord != nil {
		p.Linef("Next record: step %d (%s)", r.NextRecord.Step, r.NextRecord.Type)
	}
	if r.PendingNative != nil {
		p.Document(*r.PendingNative)
	}
	if len(r.Uploads.Uncertain) > 0 {
		p.Section("Uploads needing recovery", len(r.Uploads.Uncertain), func(p *output.Layout) {
			for _, upload := range r.Uploads.Uncertain {
				p.Line(upload.Placeholder)
			}
		})
	}
	renderResults(p, r.Results)
	renderWork(p, r.Work, r.Limits)
}

func progressCount(done, total int) string { return fmt.Sprintf("%d / %d", done, total) }

func renderProgress(p *output.Layout, records, totalRecords, families, totalFamilies, merges, totalMerges int) {
	p.Fields(output.Field("Records completed", progressCount(records, totalRecords)),
		output.Field("Families completed", progressCount(families, totalFamilies)),
		output.Field("Merges completed", progressCount(merges, totalMerges)))
}

func renderWork(p *output.Layout, work planmodel.Work, limits planmodel.PlanLimits) {
	p.Fields(output.Field("Planned record changes", work.RecordChanges), output.Field("Planned image uploads", work.ImageUploads))
	if limits.MaxRecordChanges > 0 {
		p.Fields(output.Field("Record change limit", limits.MaxRecordChanges))
	}
	if limits.MaxImageUploads > 0 {
		p.Fields(output.Field("Image upload limit", limits.MaxImageUploads))
	}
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
	if status.Complete {
		removed := make(map[string]bool, len(plan.Merges))
		for _, merge := range plan.Merges {
			removed[merge.Type.Singular+"/"+merge.Other] = true
		}
		status.Results = make(map[string]planmodel.ResultReference, len(plan.Results))
		for key, result := range plan.Results {
			if !removed[result.Type+"/"+result.Handle] {
				status.Results[key] = result
			}
		}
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
	priorFinals := make(map[resource.Reference]resource.Object, len(before.NativeEffects))
	// Visit in reverse so the first effect for each record supplies its prior state.
	for _, prior := range slices.Backward(before.NativeEffects) {
		priorFinals[resource.Reference{Type: prior.Type, Handle: prior.Handle}] = prior.After
	}
	unknown := map[string]bool{}
	// Native transactions include effects outside the original submitted records.
	for _, effect := range after.NativeEffects {
		if effect.Before == nil && effect.After == nil {
			continue
		}
		original := effect.Before
		if prior, exists := priorFinals[resource.Reference{Type: effect.Type, Handle: effect.Handle}]; exists {
			original = prior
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
		final, known := finals[key]
		if !known || final == nil && originals[key] == nil {
			continue
		}
		if diff := write.Diff(kinds[key], originals[key], final); len(diff.Changes) > 0 {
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

func (r Progress) RenderText(p *output.Layout) {
	p.Fields(output.Field("Plan", r.Plan))
	renderProgress(p, r.Completed, r.Total, r.FamiliesCompleted, r.FamiliesTotal, r.MergesCompleted, r.MergesTotal)
	renderUploads(p, r.Uploads)
	renderResults(p, r.Results)
	renderWork(p, r.Work, r.Limits)
}

func renderUploads(p *output.Layout, uploads []planmodel.SavedUpload) {
	if len(uploads) == 0 {
		return
	}
	resource.CompleteListing(uploads).Table(p, "Originals", "", []string{"Placeholder", "File", "State"}, func(upload planmodel.SavedUpload) []string {
		state := "pending"
		switch {
		case upload.Verified:
			state = "verified"
		case upload.Sent:
			state = "sent"
		}
		return []string{upload.Placeholder, upload.File, state}
	})
}

func renderResults(p *output.Layout, results map[string]planmodel.ResultReference) {
	if len(results) == 0 {
		return
	}
	p.Section("Result identities", len(results), func(p *output.Layout) {
		for _, key := range slices.Sorted(maps.Keys(results)) {
			target := results[key]
			p.Line(key+":", resource.RecordRef{Type: target.Type, GrampsID: target.GrampsID}.TextLabel())
		}
	})
}

func Details(plan planmodel.Reconciliation, path string) Progress {
	return Progress{Plan: path, Completed: plan.Completed, Total: len(plan.Steps), FamiliesCompleted: plan.FamiliesCompleted, FamiliesTotal: len(plan.Families), MergesCompleted: plan.MergesCompleted, MergesTotal: len(plan.Merges), Uploads: plan.Uploads, Results: plan.Results, Limits: plan.Limits, Work: plan.Work()}
}

// ApplyFailure is a stopped apply's details: the plan's saved status, the details of the failure that stopped it and, with --raw, the saved plan itself.
type ApplyFailure struct {
	Plan string `json:"plan"`
	SavedStatus
	Failure   output.Text               `json:"failure,omitempty"`
	SavedPlan *planmodel.Reconciliation `json:"saved_plan,omitempty"`
}

func (r ApplyFailure) RenderText(p *output.Layout) {
	p.Fields(output.Field("Plan", r.Plan))
	p.Document(r.SavedStatus)
	if r.Failure != nil {
		p.Document(r.Failure)
	}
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

func (v ApplyPreview) RenderText(p *output.Layout) {
	p.Line("Reconciliation plan", v.Plan)
	if v.Ready != nil {
		p.Fields(output.Field("Ready", *v.Ready))
	}
	p.Fields(output.Field("Records completed", progressCount(v.Completed, v.Total)))
	p.Document(v.StepsPreview)
	renderUploads(p, v.Uploads)
	if len(v.Families) > 0 {
		p.Section("Family changes", len(v.Families), func(p *output.Layout) {
			for _, family := range v.Families {
				p.Document(write.Diff(resource.Families, family.Before, family.After))
			}
		})
	}
	if len(v.Merges) > 0 {
		p.Section("Merges", len(v.Merges), func(p *output.Layout) {
			for _, merge := range v.Merges {
				p.Line(merge.Type, merge.Other, "→", merge.Survivor, string(merge.State))
			}
		})
	}
	renderResults(p, v.Results)
	renderWork(p, v.Work, v.Limits)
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
func (v *ApplyPreview) NotReady() {
	ready := false
	v.Ready = &ready
}
