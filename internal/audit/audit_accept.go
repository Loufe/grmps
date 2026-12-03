package audit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// AuditAcceptance is a reviewed-finding file kept under version control.
// Finding IDs derive from the rule, field path and record handles, so they
// survive unrelated tree changes. Each entry also binds the content hash of
// every record it names: any edit to one of those records reopens the finding.
type AuditAcceptance struct {
	Accepted []AuditAcceptedFinding `json:"accepted"`
}

type AuditAcceptedFinding struct {
	ID      string                `json:"id"`
	Rule    RuleID                `json:"rule"`
	Records []AuditAcceptedRecord `json:"records"`
	Reason  string                `json:"reason"`
}

type AuditAcceptedRecord struct {
	Type       string `json:"type"`
	GrampsID   string `json:"gramps_id"`
	Handle     string `json:"handle"`
	RecordHash string `json:"record_hash"`
}

// ParseAuditAcceptance validates a reviewed-finding file.
func ParseAuditAcceptance(data []byte) (AuditAcceptance, error) {
	var file AuditAcceptance
	if err := jsoninput.DecodeStrict(data, &file); err != nil {
		return AuditAcceptance{}, fault.InvalidInput(fmt.Errorf("accepted findings file: %w", err))
	}
	seen := map[string]bool{}
	for _, entry := range file.Accepted {
		if err := resource.ValidateItemSelector(entry.ID); err != nil || entry.Rule == "" || strings.TrimSpace(entry.Reason) == "" {
			return AuditAcceptance{}, fault.InvalidInput(fmt.Errorf("accepted findings file: entry %q needs a sha256 finding id, rule and reason", entry.ID))
		}
		if err := checkRuleID(entry.Rule); err != nil {
			return AuditAcceptance{}, fault.InvalidInput(fmt.Errorf("accepted findings file: entry %s: %w", entry.ID, err))
		}
		if seen[entry.ID] {
			return AuditAcceptance{}, fault.InvalidInput(fmt.Errorf("accepted findings file: duplicate entry %s", entry.ID))
		}
		seen[entry.ID] = true
		for _, record := range entry.Records {
			if record.Handle == "" || record.Type == "" || resource.ValidateItemSelector(record.RecordHash) != nil {
				return AuditAcceptance{}, fault.InvalidInput(fmt.Errorf("accepted findings file: entry %s has an incomplete record", entry.ID))
			}
		}
	}
	return file, nil
}

// Encode returns stable, indented JSON ordered by finding ID for readable diffs.
func (a AuditAcceptance) Encode() ([]byte, error) {
	entries := slices.Clone(a.Accepted)
	slices.SortFunc(entries, func(x, y AuditAcceptedFinding) int { return strings.Compare(x.ID, y.ID) })
	if entries == nil {
		entries = []AuditAcceptedFinding{}
	}
	data, err := json.MarshalIndent(AuditAcceptance{Accepted: entries}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// auditAcceptanceIndex maps finding IDs to reviewed entries, keeping the
// first entry for a repeated ID; parsed files never repeat one.
type auditAcceptanceIndex map[string]AuditAcceptedFinding

func (a AuditAcceptance) index() auditAcceptanceIndex {
	index := make(auditAcceptanceIndex, len(a.Accepted))
	for _, entry := range a.Accepted {
		if _, ok := index[entry.ID]; !ok {
			index[entry.ID] = entry
		}
	}
	return index
}

// acceptanceStatus compares a current finding with its reviewed entry.
// It returns "" for an unreviewed finding, "accepted" when every recorded
// content hash still matches, and "reopened" with the changed records otherwise.
func (a auditAcceptanceIndex) acceptanceStatus(finding AuditFinding) (string, AuditAcceptedFinding, []string) {
	entry, ok := a[finding.ID]
	if !ok || finding.Rule == RuleFamilyEventLinkRepeated {
		return "", entry, nil
	}
	hashes := map[string]string{}
	for _, record := range entry.Records {
		hashes[record.Type+"/"+record.Handle] = record.RecordHash
	}
	changed := []string{}
	for _, ref := range finding.Records {
		key := ref.Type + "/" + ref.Handle
		if hashes[key] != ref.RecordHash {
			changed = append(changed, ref.GrampsID)
		}
		delete(hashes, key)
	}
	for key := range hashes {
		changed = append(changed, key)
	}
	if len(changed) > 0 || entry.Rule != finding.Rule {
		slices.Sort(changed)
		return "reopened", entry, changed
	}
	return "accepted", entry, nil
}

// StaleAcceptance is an accepted entry whose finding a whole-tree audit no longer reports.
type StaleAcceptance struct {
	ID     string `json:"id"`
	Rule   RuleID `json:"rule"`
	Reason string `json:"reason"`
}

// staleEntries lists accepted entries whose rule ran over the whole tree
// without reporting their finding, so the review no longer applies. A scoped
// audit cannot tell a resolved finding from one outside its scope.
func (a AuditAcceptance) staleEntries(r *auditReporter) []StaleAcceptance {
	reported := map[string]bool{}
	for _, finding := range r.findings {
		reported[finding.ID] = true
	}
	stale := []StaleAcceptance{}
	for _, entry := range a.Accepted {
		if !reported[entry.ID] && r.enabled(entry.Rule) {
			stale = append(stale, StaleAcceptance{ID: entry.ID, Rule: entry.Rule, Reason: entry.Reason})
		}
	}
	slices.SortFunc(stale, func(x, y StaleAcceptance) int { return strings.Compare(x.ID, y.ID) })
	return stale
}

// AcceptResult is an audit accept run: the file written, the findings added and updated in request order, the entries the file now holds, and the transaction the recheck read.
type AcceptResult struct {
	File        string   `json:"file"`
	Added       []string `json:"added"`
	Updated     []string `json:"updated"`
	Entries     int      `json:"entries"`
	Transaction string   `json:"transaction"`
}

// AcceptAuditFindings records the current state of reviewed findings from a
// fresh recheck in request order. Every requested ID must be reported; an
// existing entry for the same finding is replaced.
func AcceptAuditFindings(file AuditAcceptance, recheck RecheckResult, reason string) (AuditAcceptance, AcceptResult, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return file, AcceptResult{}, fault.InvalidInput(fmt.Errorf("--reason is required"))
	}
	if len(recheck.Missing) > 0 {
		return file, AcceptResult{}, fault.InvalidInput(fmt.Errorf("findings not present in the selected audit scope: %s; select the scope that reports them", strings.Join(recheck.Missing, ", ")))
	}
	if len(recheck.Findings) == 0 {
		return file, AcceptResult{}, fault.InvalidInput(fmt.Errorf("name one or more finding IDs"))
	}
	for _, finding := range recheck.Findings {
		if finding.Rule == RuleFamilyEventLinkRepeated {
			return file, AcceptResult{}, fault.InvalidInput(fmt.Errorf("findings from %s stay visible while the repeated links exist", finding.Rule))
		}
	}
	positions := make(map[string]int, len(file.Accepted))
	for index, existing := range file.Accepted {
		if _, ok := positions[existing.ID]; !ok {
			positions[existing.ID] = index
		}
	}
	added, updated := []string{}, []string{}
	for _, finding := range recheck.Findings {
		entry := AuditAcceptedFinding{ID: finding.ID, Rule: finding.Rule, Reason: reason, Records: []AuditAcceptedRecord{}}
		for _, ref := range finding.Records {
			entry.Records = append(entry.Records, AuditAcceptedRecord{Type: ref.Type, GrampsID: ref.GrampsID, Handle: ref.Handle, RecordHash: ref.RecordHash})
		}
		if index, ok := positions[finding.ID]; ok {
			updated = append(updated, finding.ID)
			file.Accepted[index] = entry
		} else {
			added = append(added, finding.ID)
			file.Accepted = append(file.Accepted, entry)
		}
	}
	return file, AcceptResult{Added: added, Updated: updated, Entries: len(file.Accepted), Transaction: recheck.Transaction}, nil
}
