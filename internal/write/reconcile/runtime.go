// Package reconcile applies saved reconciliation plans prepared from a
// collection import: preparation and preview, checkpointed apply in phases
// (originals, records, merges and families), offline and live checks,
// and recovery of uncertain uploads and primary-event repairs.
package reconcile

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

type Options struct {
	ApplyOptions
	DryRun, Full bool
	Expect       string
	ScopePlan    func(*planmodel.Reconciliation) error
}

func (options ApplyOptions) validate() error {
	if err := options.Limits.Validate(); err != nil {
		return err
	}
	if options.BatchSize < 1 || options.BatchSize > 100 {
		return fmt.Errorf("batch size must be between 1 and 100")
	}
	return nil
}

// Run owns one complete apply invocation, including offline previews,
// lock ownership, fresh progress and recovery details.
func Run(ctx context.Context, r write.Runtime, path string, options Options) (write.Result, error) {
	if err := ctx.Err(); err != nil {
		return write.Result{}, err
	}
	if err := options.validate(); err != nil {
		return write.Result{}, err
	}
	review := write.Review{DryRun: options.DryRun, Expect: options.Expect}
	if err := review.Validate(); err != nil {
		return write.Result{}, err
	}
	if options.DryRun {
		return previewReconciliationApply(ctx, path, options)
	}
	session, err := acquirePlan(ctx, r, path)
	if err != nil {
		return write.Result{}, err
	}
	defer session.Close()
	// Load progress only under the lock, so a queued writer resumes from the
	// progress its predecessor saved. before stays independent for diffs.
	plan, err := options.loadPlan(ctx, path)
	if err != nil {
		return write.Result{}, err
	}
	if options.Expect != "" {
		hash, err := options.reviewHash(path, plan)
		if err != nil {
			return write.Result{}, err
		}
		if err := review.Check(hash, "reconciliation plan, progress or apply settings changed"); err != nil {
			return write.Result{}, err
		}
	}
	before, err := plan.Clone()
	if err != nil {
		return write.Result{}, err
	}
	plan, outcome, err := applyLocked(ctx, session, path, plan, options.ApplyOptions)
	if err != nil {
		if outcome.Outcome == "" {
			return write.Result{Value: Details(plan, path)}, err
		}
		return write.Result{}, reconciliationFailure(before, plan, path, options.Full, outcome, err)
	}
	details := Details(plan, path)
	if options.Full {
		records := []resource.Object{}
		for _, step := range plan.Steps {
			records = append(records, step.Stored)
		}
		for _, family := range plan.Families {
			records = append(records, family.Stored)
		}
		details.Records = records
	}
	return write.Result{Value: details, Outcome: outcome, Diff: reconciliationDiffs(before, plan)}, nil
}

func (options Options) loadPlan(ctx context.Context, path string) (planmodel.Reconciliation, error) {
	plan, err := Load(ctx, path)
	if err == nil && options.ScopePlan != nil {
		err = options.ScopePlan(&plan)
	}
	return plan, err
}

func (options Options) reviewHash(path string, plan planmodel.Reconciliation) (string, error) {
	path, err := canonicalReconciliationPath(path)
	if err != nil {
		return "", err
	}
	return planmodel.SavedHash(struct {
		Path, StagingDirectory string
		BatchSize              int
		Limits                 planmodel.PlanLimits
		Plan                   planmodel.Reconciliation
	}{
		Path: path, StagingDirectory: options.StagingDirectory, BatchSize: options.BatchSize,
		Limits: plan.Limits.Tighten(options.Limits), Plan: plan,
	})
}

// acquirePlan takes the write lock for a command that rewrites the plan at
// path, recording the plan in the lock's owner metadata.
func acquirePlan(ctx context.Context, r write.Runtime, path string) (*write.Session, error) {
	canonical, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	r.Owner.Plan = canonical
	return r.Acquire(ctx)
}

func previewReconciliationApply(ctx context.Context, path string, options Options) (write.Result, error) {
	plan, err := options.loadPlan(ctx, path)
	if err != nil {
		return write.Result{}, err
	}
	hash, err := options.reviewHash(path, plan)
	if err != nil {
		return write.Result{}, err
	}
	plan.Limits = plan.Limits.Tighten(options.Limits)
	notes := 0
	if options.BatchSize > 1 {
		plan, notes = orderIndependentNotes(plan)
	}
	plan, readyAfter, _, err := orderReadyFamilies(plan)
	if err != nil {
		return write.Result{}, err
	}
	preview, err := Preview(plan)
	if err != nil {
		return write.Result{}, err
	}
	preview.Plan, preview.ReviewHash = path, hash
	if err := plan.Limits.Check(plan); err != nil {
		preview.NotReady()
		return write.Result{Value: preview}, err
	}
	value := ApplyDryRun{ApplyPreview: preview, NotesOrderedFirst: notes, Batching: reconciliationBatching(plan, options.BatchSize, readyAfter), FamilySchedule: []FamilySchedule{}}
	for i := plan.FamiliesCompleted; i < len(plan.Families); i++ {
		value.FamilySchedule = append(value.FamilySchedule, FamilySchedule{Family: plan.Families[i].After.Str("handle"), AfterRecordStep: readyAfter[i]})
	}
	return write.Result{Value: value}, nil
}

// ApplyDryRun is apply --dry-run's preview: the plan's remaining writes, then how many notes move first, how creations are batched and after which record step each family is written.
type ApplyDryRun struct {
	ApplyPreview
	NotesOrderedFirst int              `json:"notes_ordered_first"`
	Batching          Batching         `json:"batching"`
	FamilySchedule    []FamilySchedule `json:"family_schedule"`
}

func (v ApplyDryRun) RenderText(p *output.Layout) {
	p.Document(v.ApplyPreview)
	p.Fields(output.Field("Batch size", v.Batching.BatchSize), output.Field("Create batches", v.Batching.CreateBatches),
		output.Field("Batched records", v.Batching.BatchedRecords), output.Field("Notes ordered first", v.NotesOrderedFirst))
	if len(v.FamilySchedule) > 0 {
		p.Section("Family schedule", len(v.FamilySchedule), func(p *output.Layout) {
			for _, family := range v.FamilySchedule {
				p.Linef("%s after step %d", family.Family, family.AfterRecordStep)
			}
		})
	}
}

// FamilySchedule names a pending family write and the record step after which it runs.
type FamilySchedule struct {
	Family          string `json:"family"`
	AfterRecordStep int    `json:"after_record_step"`
}
