package audit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

// DuplicateRule names the rule that groups kind's duplicates for batch merges
// and reports whether kind has one.
func DuplicateRule(kind resource.Type) (RuleID, bool) {
	for _, rule := range auditRules() {
		if rule.duplicates != nil && rule.collection == kind {
			return rule.ID, true
		}
	}
	return "", false
}

// selectFindings keeps the findings named by ids, in output order; without
// ids every finding is kept. Every named finding must be present.
func selectFindings(findings []AuditFinding, ids []string) ([]AuditFinding, error) {
	selected, matched := []AuditFinding{}, make(map[string]bool, len(ids))
	for _, id := range ids {
		matched[id] = false
	}
	for _, finding := range findings {
		if _, named := matched[finding.ID]; len(ids) == 0 || named {
			matched[finding.ID] = true
			selected = append(selected, finding)
		}
	}
	for _, id := range ids {
		if !matched[id] {
			return nil, fault.InvalidInput(fmt.Errorf("--findings has no finding %s", id))
		}
	}
	return selected, nil
}

// SelectNoteRefs appends to refs the notes of the selected findings: of
// note-html-entities findings, or of any finding named by ids. At most limit
// references are kept when limit is positive.
func SelectNoteRefs(refs []string, findings []AuditFinding, ids []string, limit int) ([]string, error) {
	selected, err := selectFindings(findings, ids)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		selected = slices.DeleteFunc(selected, func(finding AuditFinding) bool { return finding.Rule != RuleNoteHTMLEntities })
	}
	refs = append(refs, FindingNotes(selected)...)
	if limit > 0 && len(refs) > limit {
		refs = refs[:limit]
	}
	return refs, nil
}

// SelectDuplicateGroups combines explicit comma-separated groups with kind's
// duplicate findings among those named by ids, preserving input order, and
// keeps at most limit groups when limit is positive. Labels map each finding
// member's handle reference to its audited Gramps ID.
func SelectDuplicateGroups(kind resource.Type, explicit []string, findings []AuditFinding, ids []string, limit int) ([][]string, map[string]string, error) {
	groups, labels := [][]string{}, map[string]string{}
	for _, value := range explicit {
		group := []string{}
		for ref := range strings.SplitSeq(value, ",") {
			if ref = strings.TrimSpace(ref); ref != "" {
				group = append(group, ref)
			}
		}
		groups = append(groups, group)
	}
	rule, ok := DuplicateRule(kind)
	if !ok {
		return nil, nil, fault.InvalidInput(fmt.Errorf("%s have no duplicate rule", kind.Name))
	}
	selected, err := selectFindings(findings, ids)
	if err != nil {
		return nil, nil, err
	}
	for _, finding := range selected {
		if finding.Rule != rule {
			continue
		}
		group := []string{}
		for _, record := range finding.Records {
			handle := record.Handle
			if record.Type != kind.Singular || handle == "" {
				return nil, nil, fault.InvalidInput(fmt.Errorf("finding %s has a record that is not a %s handle", finding.ID, kind.Singular))
			}
			group = append(group, "handle:"+handle)
			if id := record.GrampsID; id != "" {
				labels["handle:"+handle] = id
			}
		}
		groups = append(groups, group)
	}
	if len(groups) == 0 {
		return nil, nil, fault.InvalidInput(errors.New("select duplicate groups with --group or --findings"))
	}
	if limit > 0 && len(groups) > limit {
		groups = groups[:limit]
	}
	for i, group := range groups {
		if len(group) < 2 {
			return nil, nil, fault.InvalidInput(fmt.Errorf("duplicate group %d needs at least two %s", i+1, kind.Name))
		}
	}
	return groups, labels, nil
}

// DuplicateImportDate reports a note-import-date finding whose note only
// repeats every owner's native date.
func DuplicateImportDate(finding AuditFinding) bool {
	return finding.Rule == RuleNoteImportDate && finding.Details.Str("relation") == "duplicates_owner_date"
}

// SelectDuplicateImportDates keeps the DuplicateImportDate findings, or those
// named by ids, which must all be such findings, in input order. At most limit
// findings are kept when limit is positive.
func SelectDuplicateImportDates(findings []AuditFinding, ids []string, limit int) ([]AuditFinding, error) {
	selected, err := selectFindings(findings, ids)
	if err != nil {
		return nil, err
	}
	kept := []AuditFinding{}
	for _, finding := range selected {
		if !DuplicateImportDate(finding) {
			if len(ids) > 0 {
				return nil, fault.InvalidInput(fmt.Errorf("finding %s is not a %s finding whose note only repeats its owners' dates", finding.ID, RuleNoteImportDate))
			}
			continue
		}
		kept = append(kept, finding)
	}
	if limit > 0 && len(kept) > limit {
		kept = kept[:limit]
	}
	return kept, nil
}

// FindingNotes returns the handle references of the findings' notes, once each.
func FindingNotes(findings []AuditFinding) []string {
	refs, seen := []string{}, map[string]bool{}
	for _, finding := range findings {
		for _, record := range finding.Records {
			if handle := record.Handle; record.Type == resource.Notes.Singular && handle != "" && !seen[handle] {
				seen[handle] = true
				refs = append(refs, "handle:"+handle)
			}
		}
	}
	return refs
}

// RecheckDuplicateImportDates audits the findings' notes afresh and refuses
// any that a fresh audit no longer reports as repeating its owners' dates.
func RecheckDuplicateImportDates(ctx context.Context, client *gramps.Client, findings []AuditFinding) error {
	subjects, ids := []string{}, []string{}
	for _, ref := range FindingNotes(findings) {
		subjects = append(subjects, resource.Notes.Singular+":"+ref)
	}
	for _, finding := range findings {
		ids = append(ids, finding.ID)
	}
	recheck, err := NewReader(client).Recheck(ctx, AuditOptions{Subjects: subjects, Rules: []string{string(RuleNoteImportDate)}}, ids)
	if err != nil {
		return err
	}
	if len(recheck.Missing) > 0 {
		return fault.StaleReview(fmt.Errorf("a fresh audit does not report %s; repeat the audit", strings.Join(recheck.Missing, ", ")))
	}
	for _, finding := range recheck.Findings {
		if !DuplicateImportDate(finding) {
			return fault.StaleReview(fmt.Errorf("finding %s is now %s, so its note no longer only repeats its owners' dates; review it before deletion", finding.ID, finding.Details.Str("relation")))
		}
	}
	return nil
}
