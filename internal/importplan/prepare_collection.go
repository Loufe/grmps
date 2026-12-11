package importplan

import (
	"context"
	"errors"
	"slices"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// CollectionPreparation loads and validates local files before session setup.
type CollectionPreparation struct {
	Bundle  collection.Bundle
	Mapping Mapping
}

func LoadCollectionPreparation(ctx context.Context, path, mapping string) (CollectionPreparation, error) {
	if err := ctx.Err(); err != nil {
		return CollectionPreparation{}, err
	}
	if mapping == "" {
		return CollectionPreparation{}, fault.InvalidInput(errors.New("mapping path is required"))
	}
	b, err := collection.LoadBundle(ctx, path)
	if err != nil {
		return CollectionPreparation{}, err
	}
	m, err := LoadMapping(ctx, mapping)
	if err != nil {
		return CollectionPreparation{}, err
	}
	return CollectionPreparation{Bundle: b, Mapping: m}, nil
}

// PreparationReport is an import preparation review: whether a plan can be saved, the review hash and groups to acknowledge, the issues, operations and candidates found, the source comparison, and once planned the link correction effects, work, limits and dry-run plan counts.
type PreparationReport struct {
	DryRun               bool                             `json:"dry_run"`
	ReviewHash           string                           `json:"review_hash,omitempty"`
	Ready                bool                             `json:"ready"`
	Complete             bool                             `json:"complete"`
	ReviewGroups         PreparationReviews               `json:"review_groups,omitzero"`
	ComparisonAvailable  bool                             `json:"comparison_available"`
	Issues               []Issue                          `json:"issues"`
	Operations           []planmodel.Operation            `json:"operations,omitzero"`
	CitationAliases      map[string]string                `json:"citation_aliases,omitempty"`
	IdentityDiagnostics  []resource.IdentityDiagnostic    `json:"identity_diagnostics,omitempty"`
	FamilyCandidates     map[string][]FamilyCandidate     `json:"family_candidates"`
	SupportingCandidates map[string][]SupportingCandidate `json:"supporting_candidates"`
	Comparison           *Comparison                      `json:"comparison,omitempty"`
	CorrectionEffects    []CorrectionEffect               `json:"correction_effects,omitzero"`
	Work                 *planmodel.Work                  `json:"work,omitempty"`
	Limits               *planmodel.PlanLimits            `json:"limits,omitempty"`
	Reconciliation       *PlannedCounts                   `json:"reconciliation,omitempty"`
}

// PlannedCounts is how many records, families and uploads a dry-run plan would write.
type PlannedCounts struct {
	Records  int `json:"records"`
	Families int `json:"families"`
	Uploads  int `json:"uploads"`
}

// Fail marks the report not ready and lists issue after the conversion's own issues.
func (r *PreparationReport) Fail(issue Issue) {
	r.Ready = false
	r.Issues = append(slices.Clip(r.Issues), issue)
}

// CollectionReview retains conversion diagnostics and acknowledgement failures
// separately from errors that prevent preparing a reconciliation preview.
type CollectionReview struct {
	Prepared        Prepared
	Report          *PreparationReport
	AcceptedChanges []string
	ReviewError     error
}

// Review converts source data and resolves acknowledgements before reconciliation planning.
func (input CollectionPreparation) Review(ctx context.Context, client *gramps.Client, opts PrepareOptions, expect string, dryRun bool) (CollectionReview, error) {
	if err := planmodel.ValidateReviewHash(expect); err != nil {
		return CollectionReview{}, err
	}
	b, m := input.Bundle, input.Mapping
	prepared, err := Prepare(ctx, client, b, m, opts)
	report := &PreparationReport{DryRun: dryRun, ComparisonAvailable: m.Previous != nil, IdentityDiagnostics: prepared.IdentityDiagnostics, FamilyCandidates: prepared.FamilyCandidates, SupportingCandidates: prepared.SupportingCandidates}
	if err != nil {
		report.Issues = []Issue{{Code: "preparation_failed", Source: "bundle", Message: err.Error()}}
		if m.Previous != nil {
			if !prepared.comparisonAttempted {
				var comparisonErr error
				prepared.Comparison, comparisonErr = CompareImports(ctx, client, b, *m.Previous, m.Records)
				err = errors.Join(err, comparisonErr)
			}
			report.Comparison = prepared.Comparison
		}
		return CollectionReview{Report: report}, err
	}
	groups := PreparationReviews{Omissions: groupReviews(prepared.omissionReviews()), Changes: []ReviewGroup{}}
	omissions, bulkOmissions, omissionErr := resolveReviews(prepared.omissionReviews(), opts.Accept, "omission/conversion")
	reviewErr := omissionErr
	if omissionErr == nil {
		reviewErr = prepared.ValidateReview(omissions)
	}
	acceptedChanges := []string{}
	bulkChanges := false
	report.Complete, report.Issues, report.Operations = b.Complete, prepared.Issues, prepared.Operations
	report.CitationAliases = prepared.CitationAliases
	if m.Previous != nil {
		comparison := prepared.Comparison
		report.Comparison, report.Complete = comparison, comparison.Complete
		groups.Changes = groupReviews(comparison.RequiredReviews())
		var changeErr error
		acceptedChanges, bulkChanges, changeErr = resolveReviews(comparison.RequiredReviews(), opts.AcceptChanges, "source-change")
		if changeErr == nil {
			changeErr = comparison.ValidateReview(acceptedChanges)
		}
		reviewErr = errors.Join(reviewErr, changeErr)
	} else if len(opts.AcceptChanges) > 0 {
		reviewErr = errors.Join(reviewErr, errors.New("--accept-change requires a comparison baseline from import match --mapping APPLIED_PLAN"))
	}
	hash, err := preparationReviewHash(b, m, prepared, groups)
	if err != nil {
		report.Ready = reviewErr == nil
		return CollectionReview{Report: report}, errors.Join(reviewErr, err)
	}
	report.ReviewHash, report.ReviewGroups = hash, groups
	if expect != "" && expect != hash {
		reviewErr = errors.Join(reviewErr, fault.StaleReview(errors.New("import preparation changed since preview; inspect the current review_hash and affected counts before acknowledging codes")))
	}
	if (bulkOmissions || bulkChanges) && expect == "" {
		reviewErr = errors.Join(reviewErr, fault.InvalidInput(errors.New("accepting an import review code requires --expect review_hash from import prepare --dry-run; inspect its affected counts and exact reviews")))
	}
	report.Ready = reviewErr == nil
	return CollectionReview{Prepared: prepared, Report: report, AcceptedChanges: acceptedChanges, ReviewError: reviewErr}, nil
}
