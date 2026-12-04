package audit

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type FindingDelta struct {
	ID      string               `json:"id"`
	Rule    RuleID               `json:"rule"`
	Change  string               `json:"change"`
	Fields  []string             `json:"fields,omitempty"`
	Records []resource.RecordRef `json:"records"`
}

type RuleDelta struct {
	Appeared    int `json:"appeared"`
	Disappeared int `json:"disappeared"`
	Changed     int `json:"changed"`
}

type ReportDiff struct {
	FromTransaction string               `json:"from_transaction"`
	ToTransaction   string               `json:"to_transaction"`
	Before          int                  `json:"before"`
	After           int                  `json:"after"`
	Rules           map[RuleID]RuleDelta `json:"rules"`
	Findings        []FindingDelta       `json:"findings"`
}

func (d ReportDiff) RenderText(p *output.Layout) {
	p.Fields(output.Field("From transaction", d.FromTransaction), output.Field("To transaction", d.ToTransaction), output.Field("Findings before", d.Before), output.Field("Findings after", d.After))
	if len(d.Rules) == 0 {
		p.Line("No finding changes")
		return
	}
	p.Section("Changes by rule", len(d.Rules), func(p *output.Layout) {
		rows := make([][]string, 0, len(d.Rules))
		for _, rule := range slices.Sorted(maps.Keys(d.Rules)) {
			delta := d.Rules[rule]
			rows = append(rows, []string{string(rule), fmt.Sprint(delta.Appeared), fmt.Sprint(delta.Disappeared), fmt.Sprint(delta.Changed)})
		}
		p.Table([]string{"Rule", "Appeared", "Disappeared", "Changed"}, rows)
	})
	p.Section("Findings", len(d.Findings), func(p *output.Layout) {
		for _, delta := range d.Findings {
			refs := make([]string, 0, len(delta.Records))
			for _, record := range delta.Records {
				refs = append(refs, record.TextLabel())
			}
			p.Line(delta.Change, string(delta.Rule), strings.Join(refs, ", "), strings.Join(delta.Fields, ", "), delta.ID)
		}
	})
}

// CompareReports measures changes in what the reports list. Findings hidden
// by an acceptance file can disappear without a corresponding record edit.
func CompareReports(before, after Report) (ReportDiff, error) {
	old, err := reportFindingIndex(before)
	if err != nil {
		return ReportDiff{}, fault.InvalidInput(fmt.Errorf("before report: %w", err))
	}
	current, err := reportFindingIndex(after)
	if err != nil {
		return ReportDiff{}, fault.InvalidInput(fmt.Errorf("after report: %w", err))
	}
	if err := comparableReports(before, after); err != nil {
		return ReportDiff{}, fault.InvalidInput(err)
	}
	diff := ReportDiff{FromTransaction: before.Transaction, ToTransaction: after.Transaction, Before: len(old), After: len(current), Rules: map[RuleID]RuleDelta{}, Findings: []FindingDelta{}}
	for id, next := range current {
		previous, ok := old[id]
		if !ok {
			diff.add(next, "appeared", nil)
			continue
		}
		fields := []string{}
		if !reflect.DeepEqual(previous.Details, next.Details) {
			fields = append(fields, "details")
		}
		if !reflect.DeepEqual(previous.Acceptance, next.Acceptance) {
			fields = append(fields, "acceptance")
		}
		if len(fields) != 0 {
			diff.add(next, "changed", fields)
		}
	}
	for id, previous := range old {
		if _, ok := current[id]; !ok {
			diff.add(previous, "disappeared", nil)
		}
	}
	slices.SortFunc(diff.Findings, func(a, b FindingDelta) int {
		if c := strings.Compare(string(a.Rule), string(b.Rule)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return diff, nil
}

func reportFindingIndex(report Report) (map[string]AuditFinding, error) {
	if !report.Complete || !report.ScopeComplete || !report.Scope.Complete || report.Records == nil || len(report.Records) != report.Total || report.Count != report.Total {
		return nil, errors.New("use a complete audit run with all its findings")
	}
	if report.Transaction == "" || report.Tree.Str("id") == "" || len(report.Rules) == 0 {
		return nil, errors.New("audit run must identify its tree, transaction and rules")
	}
	index := make(map[string]AuditFinding, len(report.Records))
	for _, finding := range report.Records {
		if finding.ID == "" || finding.Rule == "" || len(finding.Records) == 0 {
			return nil, errors.New("audit run has an incomplete finding")
		}
		if _, exists := index[finding.ID]; exists {
			return nil, fmt.Errorf("audit run repeats finding %s", finding.ID)
		}
		index[finding.ID] = finding
	}
	return index, nil
}

func comparableReports(before, after Report) error {
	switch {
	case before.Tree.Str("id") != after.Tree.Str("id"):
		return errors.New("audit reports are from different trees")
	case before.Scope.All != after.Scope.All || !slices.Equal(scopeRootKeys(before.Scope), scopeRootKeys(after.Scope)):
		return errors.New("audit reports have different scopes")
	case !slices.Equal(slices.Sorted(slices.Values(before.Rules)), slices.Sorted(slices.Values(after.Rules))):
		return errors.New("audit reports use different rules")
	case acceptanceMode(before.Acceptance) != acceptanceMode(after.Acceptance):
		return errors.New("audit reports use different acceptance display modes")
	default:
		return nil
	}
}

func scopeRootKeys(scope ReportScope) []string {
	keys := make([]string, 0, len(scope.Roots))
	for _, ref := range scope.Roots {
		keys = append(keys, ref.Type+"/"+ref.Handle)
	}
	slices.Sort(keys)
	return keys
}

func acceptanceMode(summary *AcceptanceSummary) string {
	switch {
	case summary == nil:
		return "none"
	case summary.AcceptedShown:
		return "shown"
	default:
		return "hidden"
	}
}

func (d *ReportDiff) add(finding AuditFinding, change string, fields []string) {
	refs := make([]resource.RecordRef, 0, len(finding.Records))
	for _, record := range finding.Records {
		refs = append(refs, record.RecordRef)
	}
	d.Findings = append(d.Findings, FindingDelta{finding.ID, finding.Rule, change, fields, refs})
	count := d.Rules[finding.Rule]
	switch change {
	case "appeared":
		count.Appeared++
	case "disappeared":
		count.Disappeared++
	default:
		count.Changed++
	}
	d.Rules[finding.Rule] = count
}
