package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestAuditDiffComparesFindingsOffline(t *testing.T) {
	cleanEnvironment(t)
	ref := resource.RecordRef{Type: "citation", Handle: "example-handle", GrampsID: "C1"}
	finding := func(id string, rule audit.RuleID, value string) audit.AuditFinding {
		return audit.AuditFinding{
			ID: id, Rule: rule, Details: resource.Object{"value": value},
			Records: []audit.FindingRecord{{RecordLabel: audit.RecordLabel{RecordRef: ref}}},
		}
	}
	before := audit.Report{
		Transaction: "1", Tree: resource.Object{"id": "example-tree"},
		Scope:         audit.ReportScope{Complete: true, Roots: []audit.RecordLabel{{RecordRef: ref, Label: "Previous label"}}},
		ScopeComplete: true, Complete: true, Count: 2, Total: 2,
		Rules: []string{"citation-locator-empty", "citation-duplicate", "note-type-variant"},
		Records: []audit.AuditFinding{
			finding("blank", "citation-locator-empty", "missing"),
			finding("changed", "note-type-variant", "old evidence"),
		},
	}
	after := before
	after.Transaction = "2"
	after.Scope.Roots = []audit.RecordLabel{{RecordRef: ref, Label: "Current label"}}
	after.Rules = []string{"citation-duplicate", "note-type-variant", "citation-locator-empty"}
	after.Records = []audit.AuditFinding{
		finding("changed", "note-type-variant", "new evidence"),
		finding("new", "citation-duplicate", "found"),
	}
	before.Records[1].Records = []audit.FindingRecord{}
	after.Records[0].Records = []audit.FindingRecord{}
	dir := t.TempDir()
	oldPath, newPath := filepath.Join(dir, "before.json"), filepath.Join(dir, "after.json")
	writeDiffFixture(t, oldPath, before)
	writeDiffFixture(t, newPath, after)
	args := []string{"audit", "diff", "--before", oldPath, "--after", newPath}
	out, _, err := execute(t, "", args...)
	var result audit.ReportDiff
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.FromTransaction != "1" || result.ToTransaction != "2" || len(result.Findings) != 3 {
		t.Fatal(out, err)
	}
	if result.Rules["citation-duplicate"] != (audit.RuleDelta{Appeared: 1}) || result.Rules["citation-locator-empty"] != (audit.RuleDelta{Disappeared: 1}) ||
		result.Rules["note-type-variant"] != (audit.RuleDelta{Changed: 1}) || !reflect.DeepEqual(result.Findings[2].Fields, []string{"details"}) {
		t.Fatal(result)
	}
	legacy, err := resource.ObjectOf(after)
	if err != nil {
		t.Fatal(err)
	}
	legacy["acceptance"] = resource.Object{"accepted": 1}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", args...); err == nil || !strings.Contains(err.Error(), "acceptance") {
		t.Fatal("report that filtered findings was accepted", err)
	}
	after.Records = []audit.AuditFinding{}
	after.Count, after.Total = 0, 0
	writeDiffFixture(t, newPath, after)
	out, _, err = execute(t, "", args...)
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.After != 0 || len(result.Findings) != 2 {
		t.Fatal("a complete zero-finding report must be comparable", out, err)
	}
	after.Records = nil
	writeDiffFixture(t, newPath, after)
	if _, _, err := execute(t, "", args...); err == nil || !strings.Contains(err.Error(), "all its findings") {
		t.Fatal("a zero-count summary must be refused", err)
	}
	after.Records = []audit.AuditFinding{}
	after.Scope.Roots[0].Handle = "other-handle"
	writeDiffFixture(t, newPath, after)
	if _, _, err := execute(t, "", args...); err == nil || !strings.Contains(err.Error(), "different scopes") {
		t.Fatal("different scoped roots must be refused", err)
	}
}

func writeDiffFixture(t *testing.T, path string, report audit.Report) {
	t.Helper()
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0600); err != nil {
		t.Fatal(err)
	}
}
