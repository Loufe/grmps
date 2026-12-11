package audit

import (
	"context"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

const MaxImportDateBatchChanges = 25

// ImportDatePlan is a read-only batch proposal. Records are audit findings
// for notes delete --findings, which prepares and reviews one fresh batch.
type ImportDatePlan struct {
	Tree             resource.Object     `json:"tree"`
	Transaction      string              `json:"transaction"`
	Scope            ReportScope         `json:"scope"`
	MaxRecordChanges int                 `json:"max_record_changes"`
	Eligible         int                 `json:"eligible"`
	RecordChanges    int                 `json:"record_changes"`
	Exceptions       map[string][]string `json:"exceptions"`
	Batches          []ImportDateBatch   `json:"batches"`
	Records          []AuditFinding      `json:"records"`
}

type ImportDateBatch struct {
	FindingIDs    []string `json:"finding_ids"`
	RecordChanges int      `json:"record_changes"`
}

func (p ImportDatePlan) RenderText(layout *output.Layout) {
	layout.Fields(output.Field("Tree", p.Tree.Str("name")), output.Field("Transaction", p.Transaction))
	p.Scope.renderText(layout)
	layout.Fields(output.Field("Import-date findings", len(p.Records)), output.Field("Eligible notes", p.Eligible),
		output.Field("Batches", len(p.Batches)), output.Field("Record changes", p.RecordChanges),
		output.Field("Record-change limit per batch", p.MaxRecordChanges))
	counts := make(map[string]int, len(p.Exceptions))
	for reason, ids := range p.Exceptions {
		counts[reason] = len(ids)
	}
	output.Counts(layout, "Exceptions", counts)
}

// PlanImportDates proposes deletion batches from a complete read of the chosen
// audit scope. Each owner counts once per batch, even if several notes refer to it.
func (r *Reader) PlanImportDates(ctx context.Context, options AuditOptions, limit int) (ImportDatePlan, error) {
	if limit < 1 || limit > MaxImportDateBatchChanges {
		return ImportDatePlan{}, fault.InvalidInput(fmt.Errorf("import-date batch limit must be between 1 and %d record changes", MaxImportDateBatchChanges))
	}
	options.Rules = []string{string(RuleNoteImportDate)}
	options.Limit, options.Summary = 0, false
	report, _, _, err := r.evidence(ctx, options)
	if err != nil {
		return ImportDatePlan{}, err
	}
	plan := ImportDatePlan{Tree: report.Tree, Transaction: report.Transaction, Scope: report.Scope,
		MaxRecordChanges: limit, Records: report.Records, Exceptions: map[string][]string{}, Batches: []ImportDateBatch{}}
	plan.pack()
	return plan, nil
}

type importDateCandidate struct {
	id     string
	owners []string
}

func (p *ImportDatePlan) pack() {
	candidates := []importDateCandidate{}
	for _, finding := range p.Records {
		if !DuplicateImportDate(finding) {
			p.Exceptions[finding.Class] = append(p.Exceptions[finding.Class], finding.ID)
			continue
		}
		owners, _ := finding.Details["owners"].([]dateOwner)
		if len(owners)+1 > p.MaxRecordChanges {
			const overBudget = "exceeds_record_change_limit"
			p.Exceptions[overBudget] = append(p.Exceptions[overBudget], finding.ID)
			continue
		}
		keys := make([]string, 0, len(owners))
		for _, owner := range owners {
			keys = append(keys, owner.Type+"/"+owner.Handle)
		}
		slices.Sort(keys)
		candidates = append(candidates, importDateCandidate{id: finding.ID, owners: keys})
	}
	// Keep notes with the same owners together where the batch budget allows.
	slices.SortStableFunc(candidates, func(a, b importDateCandidate) int { return slices.Compare(a.owners, b.owners) })
	var batch ImportDateBatch
	owners := map[string]bool{}
	for _, candidate := range candidates {
		count := batch.RecordChanges + 1
		for _, owner := range candidate.owners {
			if !owners[owner] {
				count++
			}
		}
		if count > p.MaxRecordChanges {
			p.addBatch(batch)
			batch = ImportDateBatch{}
			clear(owners)
			count = len(candidate.owners) + 1
		}
		batch.FindingIDs = append(batch.FindingIDs, candidate.id)
		batch.RecordChanges = count
		for _, owner := range candidate.owners {
			owners[owner] = true
		}
	}
	if len(batch.FindingIDs) > 0 {
		p.addBatch(batch)
	}
}

func (p *ImportDatePlan) addBatch(batch ImportDateBatch) {
	p.Batches = append(p.Batches, batch)
	p.Eligible += len(batch.FindingIDs)
	p.RecordChanges += batch.RecordChanges
}
