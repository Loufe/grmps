package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestGEDCOMCLIImportUsesReviewedMapping(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "synthetic.ged")
	text := "0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 DATE 1900\n0 TRLR\n"
	if err := os.WriteFile(file, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(t.TempDir(), "selected.json")
	executeImport(t, base, "collection", "extract", file, "--person", "person:@I1@", "--output", bundlePath)
	if len(fake.Requests()) != 0 {
		t.Fatal("offline extraction contacted Gramps")
	}
	mappingPath := filepath.Join(t.TempDir(), "reviewed.json")
	executeImport(t, base, "import", "match", bundlePath, "--output", mappingPath)
	mapping, err := importplan.LoadMapping(t.Context(), mappingPath)
	if err != nil {
		t.Fatal(err)
	}
	reviewed := false
	for i := range mapping.Records {
		if mapping.Records[i].Source == "person:@I1@" {
			if mapping.Records[i].Action != importplan.ActionUnresolved {
				t.Fatalf("person creation bypassed review: %+v", mapping.Records[i])
			}
			mapping.Records[i].Action, reviewed = importplan.ActionCreate, true
		}
	}
	if !reviewed {
		t.Fatal("selected person missing from mapping")
	}
	data, err := json.Marshal(mapping)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mappingPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	preview := executeImport(t, base, "import", "prepare", bundlePath, "--mapping", mappingPath, "--dry-run")
	if preview["ready"] != true || preview["dry_run"] != true || len(resource.List(preview["operations"])) == 0 {
		t.Fatalf("reviewed GEDCOM import not ready: %+v", preview)
	}
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", bundlePath, "--mapping", mappingPath, "--output", planPath)
	plan, err := reconcile.Load(t.Context(), planPath)
	if err != nil || len(plan.Steps) == 0 || plan.Results[importplan.OperationKey("person:@I1@")].Handle == "" {
		t.Fatalf("reviewed mapping did not produce a saved plan: %+v, %v", plan, err)
	}
	if writes := mutations(fake.Requests()); len(writes) != 0 {
		t.Fatalf("match/prepare wrote Gramps: %+v", writes)
	}
}

func TestGEDCOMImportPrepareRequiresReviewForNullPointerDetails(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "synthetic.ged")
	text := "0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 DATE 1900\n2 SOUR @VOID@\n3 PAGE page 42\n3 NOTE Qualification that must survive\n0 TRLR\n"
	if err := os.WriteFile(file, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(t.TempDir(), "selected.json")
	executeImport(t, base, "collection", "extract", file, "--person", "person:@I1@", "--output", bundlePath)
	bundle, err := collection.LoadBundle(t.Context(), bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	warning := slices.IndexFunc(bundle.Diagnostics, func(d collection.Diagnostic) bool { return d.Code == "null_pointer_details" })
	if bundle.Complete || warning < 0 {
		t.Fatalf("selected branch lost null-pointer warning: %+v", bundle)
	}
	owner := bundle.Diagnostics[warning].Ref
	mappingPath := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", bundlePath, "--create-unmatched", "--output", mappingPath)
	preview := importReview(t, base, "import", "prepare", bundlePath, "--mapping", mappingPath, "--dry-run")
	issues := resource.List(preview["issues"])
	if preview["ready"] != false || !slices.ContainsFunc(issues, func(issue resource.Object) bool {
		return issue.Str("code") == "source_null_pointer_details" && issue.Str("source") == owner
	}) {
		t.Fatalf("prepare did not require review on original evidence owner: %+v", preview)
	}
	for _, operation := range resource.List(preview["operations"]) {
		if operation.Str("type") == "source" || operation.Str("type") == "citation" {
			t.Errorf("null source fabricated a record: %+v", operation)
		}
	}
	planPath := filepath.Join(t.TempDir(), "plan.json")
	_, _, err = execute(t, "", append(base, "import", "prepare", bundlePath, "--mapping", mappingPath, "--output", planPath)...)
	if err == nil || !strings.Contains(err.Error(), "review required") {
		t.Fatalf("unreviewed evidence omission saved a plan: %v", err)
	}
	if _, err := os.Stat(planPath); !os.IsNotExist(err) {
		t.Fatalf("unreviewed plan exists: %v", err)
	}
	if writes := mutations(fake.Requests()); len(writes) != 0 {
		t.Fatalf("review workflow wrote Gramps: %+v", writes)
	}
}

func TestCollectionExtractCopiesNoUnselectedPlaceOccurrences(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "synthetic.ged")
	text := "0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 PLAC Town, Exampleland\n0 @I2@ INDI\n1 NAME Sam /Example/\n1 RESI\n2 PLAC Village, Exampleland\n3 NOTE Private note about Sam\n0 TRLR\n"
	if err := os.WriteFile(file, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "branch.json")
	if _, _, err := execute(t, "", "collection", "extract", file, "--person", "person:@I1@", "--output", output); err != nil {
		t.Fatal(err)
	}
	b, err := collection.LoadBundle(t.Context(), output)
	if err != nil || len(b.Tables) != 1 {
		t.Fatalf("extract bundle: %+v %v", b, err)
	}
	var lines []string
	for _, row := range b.Tables[0].Rows {
		lines = append(lines, row.String("Text"))
	}
	if copied := strings.Join(lines, "\n"); !strings.Contains(copied, "2 PLAC Town, Exampleland") || strings.Contains(copied, "Village") || strings.Contains(copied, "Private note") {
		t.Fatalf("bundle lines are not limited to the selected person: %q", copied)
	}
}
