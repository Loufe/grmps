package importplan

import (
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// WriteText shows the full mapping --result record selects as data.
func (m Mapping) WriteText(w io.Writer) error { return output.WriteData(w, m) }

func (m MatchSummary) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Mapping", m.Mapping), output.Field("Server", m.Server), output.Field("Tree", m.Tree),
		output.Field("Source SHA256", m.SourceSHA256), output.Field("Ready to prepare", m.Ready))
	if m.Complete != nil {
		p.Fields(output.Field("Complete", *m.Complete))
	}
	output.Counts(p, "Mapping decisions", m.Counts)
	p.Lines("Unresolved records", m.Unresolved)
	if m.Mapping != "" && !m.Ready {
		p.Line("Review each unresolved record in the saved mapping before running import prepare.")
	}
	identityDiagnostics(p, m.IdentityDiagnostics)
	if m.Comparison != nil {
		p.Document(*m.Comparison)
	}
	return p.Err()
}

func (r PreparationReport) WriteText(w io.Writer) error {
	text := output.NewText(w)
	if r.DryRun {
		text.Line("Dry run")
	}
	text.Fields(output.Field("Review hash", r.ReviewHash), output.Field("Ready to prepare", r.Ready),
		output.Field("Complete", r.Complete))
	r.renderPlanned(text)
	text.Document(r.ReviewGroups)
	r.renderReviewHints(text)
	text.Section("Issues", len(r.Issues), func(text *output.Layout) {
		for _, issue := range r.Issues {
			text.Document(issue)
		}
	})
	identityDiagnostics(text, r.IdentityDiagnostics)
	r.renderCandidates(text)
	if r.Comparison != nil {
		text.Document(*r.Comparison)
	}
	return text.Err()
}

func (r PreparationReport) renderReviewHints(p *output.Layout) {
	if r.Ready {
		return
	}
	if len(r.ReviewGroups.Omissions) > 0 {
		p.Line("Use --accept-omission CODE:SOURCE for each omission you have reviewed.")
	}
	if len(r.ReviewGroups.Changes) > 0 {
		p.Line("Use --accept-change KEY for each source change you have reviewed.")
	}
}

func (r PreparationReport) renderPlanned(text *output.Layout) {
	if r.Reconciliation != nil {
		text.Fields(output.Field("Record steps", r.Reconciliation.Records), output.Field("Family steps", r.Reconciliation.Families),
			output.Field("Uploads", r.Reconciliation.Uploads))
	}
	if r.Work != nil {
		text.Fields(output.Field("Record changes", r.Work.RecordChanges), output.Field("Image uploads", r.Work.ImageUploads))
	}
	if r.Limits != nil {
		text.Fields(output.Field("Record change limit", r.Limits.MaxRecordChanges), output.Field("Image upload limit", r.Limits.MaxImageUploads))
	}
	if len(r.Operations) > 0 {
		byType := map[string]int{}
		for _, plan := range r.Operations {
			byType[plan.Type]++
		}
		output.Counts(text, "Operations by type", byType)
	}
	if len(r.CorrectionEffects) > 0 {
		text.Section("Link corrections", len(r.CorrectionEffects), func(text *output.Layout) {
			for _, effect := range r.CorrectionEffects {
				text.Document(effect)
			}
		})
	}
}

func (r PreparationReport) renderCandidates(text *output.Layout) {
	if len(r.FamilyCandidates) > 0 {
		renderCandidates(text, "Family candidates", r.FamilyCandidates, func(c FamilyCandidate) []string { return []string{c.GrampsID, strings.Join(c.Reasons, ", ")} })
	}
	if len(r.SupportingCandidates) > 0 {
		renderCandidates(text, "Supporting record candidates", r.SupportingCandidates, func(c SupportingCandidate) []string { return []string{c.GrampsID, strings.Join(c.Reasons, ", ")} })
	}
}

func renderCandidates[T any](p *output.Layout, label string, candidates map[string][]T, row func(T) []string) {
	rows := [][]string{}
	for _, source := range slices.Sorted(maps.Keys(candidates)) {
		for _, candidate := range candidates[source] {
			rows = append(rows, append([]string{source}, row(candidate)...))
		}
	}
	p.Section(label, len(rows), func(p *output.Layout) {
		p.Table([]string{"Source", "Candidate", "Reasons"}, rows)
	})
}

func (r PreparationReviews) WriteText(w io.Writer) error {
	p := output.NewText(w)
	renderReviewGroups(p, "Omissions to review", r.Omissions)
	renderReviewGroups(p, "Changes to review", r.Changes)
	return p.Err()
}

func renderReviewGroups(p *output.Layout, label string, groups []ReviewGroup) {
	if len(groups) == 0 {
		return
	}
	p.Section(label, len(groups), func(p *output.Layout) {
		rows := make([][]string, 0, len(groups))
		for _, group := range groups {
			rows = append(rows, []string{group.Code, strconv.Itoa(group.Count)})
		}
		p.Table([]string{"Review code", "Count"}, rows)
	})
}

func (i Issue) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(i.Key(), i.Message)
	return p.Err()
}

func (e CorrectionEffect) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(planmodel.RecordDiff{Action: e.Key, Changes: e.Changes})
	if len(e.Memberships) > 0 {
		p.Fields(output.Field("Reciprocal memberships", len(e.Memberships)))
	}
	return p.Err()
}

func (c Comparison) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Comparison complete", c.Complete))
	output.Counts(p, "Source changes by state", c.Counts)
	p.Section("Source changes", len(c.Changes), func(p *output.Layout) {
		for _, change := range c.Changes {
			change.renderText(p)
		}
	})
	if len(c.LinkCorrections) > 0 {
		p.Section("Proposed link corrections", len(c.LinkCorrections), func(p *output.Layout) {
			for _, link := range c.LinkCorrections {
				p.Line(link.Key, link.Owner, link.Target, link.Blocked)
			}
		})
	}
	return p.Err()
}

func (c SourceChange) renderText(p *output.Layout) {
	p.Line(c.Source, c.Label, strings.ReplaceAll(c.State, "_", " "), c.Message)
	p.Indent(func(p *output.Layout) {
		if c.ReviewRequired {
			p.Fields(output.Field("Review key", c.Key))
		}
		if len(c.SourceChanges) > 0 {
			p.Document(planmodel.RecordDiff{Action: "Source field changes", Changes: c.SourceChanges})
		}
		if len(c.TargetChanges) > 0 {
			p.Document(planmodel.RecordDiff{Action: "Target field changes", Changes: c.TargetChanges})
		}
	})
}

func identityDiagnostics(p *output.Layout, diagnostics []resource.IdentityDiagnostic) {
	if len(diagnostics) > 0 {
		p.Section("Identity diagnostics", len(diagnostics), func(p *output.Layout) {
			for _, detail := range diagnostics {
				p.Line(detail.GrampsID, detail.Provider, detail.ID, detail.Message)
			}
		})
	}
}
