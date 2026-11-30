package reconcile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

type CollectionPrepareOptions struct {
	Limits  planmodel.PlanLimits
	Expect  string
	Convert importplan.PrepareOptions
	DryRun  bool
}

// PreparedCollection retains the conversion report on every later failure.
// Preview describes a complete new plan; callers publish it before presenting
// that preview as saved. Preparation never publishes a file or mutates Gramps.
type PreparedCollection struct {
	Plan    planmodel.Reconciliation
	Report  *importplan.PreparationReport
	Preview *CollectionPreview
}

// CollectionPreview is a new import plan's preview: its remaining writes and progress, then the review groups and issues it was approved with, its identity diagnostics, the link corrections it applies and where its data came from.
type CollectionPreview struct {
	ApplyPreview
	ReviewGroups        importplan.PreparationReviews `json:"review_groups"`
	Issues              []importplan.Issue            `json:"issues"`
	IdentityDiagnostics []resource.IdentityDiagnostic `json:"identity_diagnostics,omitempty"`
	CorrectionEffects   []importplan.CorrectionEffect `json:"correction_effects"`
	Provenance          ProvenanceSummary             `json:"provenance"`
}

func (v CollectionPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(v.ApplyPreview)
	p.Document(v.ReviewGroups)
	p.Fields(output.Field("Source format", v.Provenance.Format), output.Field("Baseline records", v.Provenance.BaselineRecords),
		output.Field("Mappings", len(v.Provenance.Mappings)), output.Field("Accepted omissions", len(v.Provenance.Omissions)))
	if len(v.Issues) > 0 {
		p.Section("Issues", len(v.Issues), func(p *output.Layout) {
			for _, issue := range v.Issues {
				p.Document(issue)
			}
		})
	}
	if len(v.CorrectionEffects) > 0 {
		p.Section("Link corrections", len(v.CorrectionEffects), func(p *output.Layout) {
			for _, correction := range v.CorrectionEffects {
				p.Document(correction)
			}
		})
	}
	return p.Err()
}

// ProvenanceSummary is where an import plan's data came from, counting the baseline's records instead of listing them.
type ProvenanceSummary struct {
	Format          string                     `json:"format"`
	SHA256          string                     `json:"sha256"`
	Mappings        []planmodel.ImportIdentity `json:"mappings"`
	Omissions       []string                   `json:"omissions"`
	BaselineSHA256  string                     `json:"baseline_sha256"`
	BaselineRecords int                        `json:"baseline_records"`
	ReviewedChanges []string                   `json:"reviewed_changes"`
	ReviewedLinks   []string                   `json:"reviewed_links"`
}

// PrepareLoadedCollection plans reviewed conversion output, preserving its
// diagnostics on every later failure. It never publishes a plan or mutates Gramps.
func PrepareLoadedCollection(ctx context.Context, client *gramps.Client, input importplan.CollectionPreparation, o CollectionPrepareOptions) (PreparedCollection, error) {
	if err := o.Limits.Validate(); err != nil {
		return PreparedCollection{}, err
	}
	if err := planmodel.ValidateReviewHash(o.Expect); err != nil {
		return PreparedCollection{}, err
	}
	reviewed, err := input.Review(ctx, client, o.Convert, o.Expect, o.DryRun)
	if err != nil {
		return PreparedCollection{Report: reviewed.Report}, err
	}
	prepared, report, reviewErr := reviewed.Prepared, reviewed.Report, reviewed.ReviewError
	b, acceptedChanges := input.Bundle, reviewed.AcceptedChanges
	if !o.DryRun && reviewErr != nil {
		return PreparedCollection{Report: report}, reviewErr
	}
	plan, err := Prepare(ctx, client, prepared.Operations)
	if err != nil {
		report.Fail(importplan.Issue{Code: "reconciliation_failed", Source: "bundle", Message: err.Error()})
		return PreparedCollection{Plan: plan, Report: report}, errors.Join(reviewErr, err)
	}
	guards, err := prepared.BindGuards(ctx, client, plan)
	if err != nil {
		report.Fail(importplan.Issue{Code: "reconciliation_failed", Source: "bundle", Message: err.Error()})
		return PreparedCollection{Plan: plan, Report: report}, errors.Join(reviewErr, err)
	}
	plan.Guards = append(plan.Guards, guards...)
	effects, err := prepared.ComposeCorrections(ctx, client, &plan)
	if err != nil {
		report.Ready = false
		return PreparedCollection{Plan: plan, Report: report}, errors.Join(reviewErr, err)
	}
	if len(prepared.Corrections) > 0 {
		if _, conflicts, err := Check(ctx, client, plan); err != nil || len(conflicts) > 0 {
			err = errors.Join(append(conflicts, err)...)
			report.Ready = false
			return PreparedCollection{Plan: plan, Report: report}, errors.Join(reviewErr, fmt.Errorf("validate reviewed link corrections: %w", err))
		}
	}
	report.CorrectionEffects = effects
	limitErr := SetLimits(ctx, client, &plan, o.Limits)
	work, limits := plan.Work(), plan.Limits
	report.Work, report.Limits = &work, &limits
	if limitErr != nil {
		report.Ready = false
		return PreparedCollection{Plan: plan, Report: report}, errors.Join(reviewErr, limitErr)
	}
	if o.DryRun {
		report.Reconciliation = &importplan.PlannedCounts{Records: len(plan.Steps), Families: len(plan.Families), Uploads: len(plan.Uploads)}
		return PreparedCollection{Plan: plan, Report: report}, reviewErr
	}
	if err := bindCollectionProvenance(&plan, b, prepared, acceptedChanges, report.ReviewHash, o.Convert.CorrectLinks); err != nil {
		report.Ready = false
		return PreparedCollection{Plan: plan, Report: report}, err
	}

	planned, err := Preview(plan)
	if err != nil {
		report.Ready = false
		return PreparedCollection{Plan: plan, Report: report}, err
	}
	ready, provenance := true, plan.Provenance
	planned.Ready, planned.ReviewHash = &ready, report.ReviewHash
	preview := &CollectionPreview{ApplyPreview: planned, ReviewGroups: report.ReviewGroups, Issues: prepared.Issues, IdentityDiagnostics: prepared.IdentityDiagnostics, CorrectionEffects: effects,
		Provenance: ProvenanceSummary{Format: provenance.Format, SHA256: provenance.SHA256, Mappings: provenance.Mappings, Omissions: provenance.Omissions, BaselineSHA256: provenance.BaselineSHA256, BaselineRecords: len(provenance.Baseline.Records), ReviewedChanges: provenance.ReviewedChanges, ReviewedLinks: provenance.ReviewedLinks}}
	return PreparedCollection{Plan: plan, Report: report, Preview: preview}, nil
}

func bindCollectionProvenance(plan *planmodel.Reconciliation, b collection.Bundle, prepared importplan.Prepared, acceptedChanges []string, reviewHash string, correctLinks []string) error {
	baseline, err := importplan.ComparisonBaseline(b)
	if err != nil {
		return err
	}
	baselineHash, err := importplan.BundleHash(baseline)
	if err != nil {
		return err
	}
	plan.Provenance = &planmodel.ImportProvenance{Format: b.Origin.Format, SHA256: b.Origin.SHA256, ReviewHash: reviewHash, Mappings: []planmodel.ImportIdentity{}, Omissions: []string{}, Baseline: &baseline, BaselineSHA256: baselineHash, ReviewedChanges: acceptedChanges, ReviewedLinks: slices.Clone(correctLinks)}
	snapshot, err := b.Snapshot()
	if err != nil {
		return err
	}
	for _, match := range prepared.Mappings {
		if match.Action == importplan.ActionOmit {
			plan.Provenance.Omissions = append(plan.Provenance.Omissions, match.Source)
			continue
		}
		result, ok := plan.Results[importplan.OperationKey(match.Source)]
		if !ok {
			return fmt.Errorf("missing prepared identity %s", match.Source)
		}
		record, _ := snapshot.Get(match.Source)
		ids := []resource.Object{}
		for _, id := range record.Identities {
			ids = append(ids, resource.Object{"provider": id.Provider, "tree": id.Tree, "id": id.ID})
		}
		plan.Provenance.Mappings = append(plan.Provenance.Mappings, planmodel.ImportIdentity{Source: match.Source, Kind: match.Kind, Handle: result.Handle, Identities: ids, Fingerprint: match.Fingerprint})
	}
	for _, issue := range prepared.Issues {
		plan.Provenance.Omissions = append(plan.Provenance.Omissions, issue.Key()+": "+issue.Message)
	}
	return nil
}
