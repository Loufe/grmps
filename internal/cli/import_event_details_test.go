package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestReusedEventRetainsChangedSourceDetailsWithoutReplacingResearch(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t, "UPDATE EventTable SET Details='Original source details' WHERE EventID=7;")
	old := mustImportPlan(t, prior)
	handle := old.Results["src_event_7"].Handle
	event := fake.Record(resource.Events, handle)
	event["description"] = "Manually researched description"
	event["private"] = true
	event["future_evidence"] = resource.Object{"qualification": "Keep this"}
	fake.Seed(t, "events", event)
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, "UPDATE EventTable SET Details='New details supplied by Ancestry' WHERE EventID=7;")
	mapping := saveComparisonMatches(t, base, second, prior)
	m, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Records {
		if m.Records[i].Source == "event:7" {
			m.Records[i].Action = "existing"
			m.Records[i].Ref = handle
			m.Records[i].Snapshot = nil
			m.Records[i].Preserved = false
		}
	}
	if err := os.WriteFile(mapping, mustJSON(t, m), 0600); err != nil {
		t.Fatal(err)
	}
	preview := importReview(t, base, "import", "prepare", second, "--mapping", mapping, "--dry-run")
	planPath := filepath.Join(t.TempDir(), "plan.json")
	args := []string{"import", "prepare", second, "--mapping", mapping, "--output", planPath}
	for _, change := range resource.List(preview.Obj("comparison")["changes"]) {
		if change["review_required"] == true {
			args = append(args, "--accept-change", change.Str("key"))
		}
	}
	executeImport(t, base, args...)
	executeImport(t, base, "reconcile", "apply", planPath)
	stored := fake.Record(resource.Events, handle)
	if stored.Str("description") != "Manually researched description" || stored["private"] != true || stored.Obj("future_evidence").Str("qualification") != "Keep this" {
		t.Fatal("source details replaced research, privacy or unknown fields", stored)
	}
	notes := 0
	for _, ref := range stored["note_list"].([]any) {
		note := fake.Record(resource.Notes, ref.(string))
		if strings.Contains(note.Obj("text").Str("string"), "New details supplied by Ancestry") {
			notes++
			if note.Str("type") != "Source text" || note["private"] != true {
				t.Fatal("source details lost evidence type/privacy", note)
			}
		}
	}
	if notes != 1 {
		t.Fatal("new source details not retained exactly once", stored)
	}
	repeatedMapping := saveComparisonMatches(t, base, second, planPath)
	repeatedPath := filepath.Join(t.TempDir(), "repeat.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", repeatedMapping, "--output", repeatedPath)
	repeated := mustImportPlan(t, repeatedPath)
	if len(repeated.Steps)+len(repeated.Families)+len(repeated.Uploads) != 0 {
		t.Fatal("repeated export duplicated source details or other records", repeated.Steps)
	}
}
