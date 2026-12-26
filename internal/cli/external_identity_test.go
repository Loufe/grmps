package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
)

func TestPersonExternalIdentityEdits(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"alice","gramps_id":"I1","primary_name":{"first_name":"Alice"},"attribute_list":[{"type":"Occupation","value":"Mason","future":"keep"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"other","gramps_id":"I2","primary_name":{"first_name":"Other"},"attribute_list":[{"type":"FamilySearch ID","value":"ABCD-123"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"broken","gramps_id":"I3","primary_name":{"first_name":"Unrelated"},"attribute_list":[{"type":"FamilySearch ID","value":"invalid"},{"type":"Ancestry ID","value":"100:1030:999"},{"type":"Ancestry ID","value":"101:1030:999"}]}`)
	args := []string{"people", "edit", "I1", "--external-id", "https://www.ancestry.ca/family-tree/person/tree/200/person/100/facts", "--external-id", "familysearch:test-123", "--external-id", "https://www.wikitree.com/wiki/example-12"}
	start := len(fake.Requests())
	executeImport(t, base, append(args, "--dry-run")...)
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("preview wrote")
	}
	executeImport(t, base, args...)
	alice := fake.Record(resource.People, "alice")
	ids, err := resource.PersonExternalIdentities(alice)
	if err != nil || len(ids) != 3 || ids[0].ID != "100:1030:200" || resource.List(alice["attribute_list"])[3].Str("value") != "Example-12" || resource.List(alice["attribute_list"])[0].Str("future") != "keep" {
		t.Fatal(alice, err)
	}
	start = len(fake.Requests())
	executeImport(t, base, args...)
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("repeat edit wrote")
	}
	start = len(fake.Requests())
	if _, _, err := execute(t, "", append(base, "people", "edit", "I1", "--external-id", "familysearch:ABCD-123")...); err == nil {
		t.Fatal("other person's PID accepted")
	}
	if _, _, err := execute(t, "", append(base, "people", "edit", "I1", "--external-id", "wikitree:Example-13")...); err == nil || !strings.Contains(err.Error(), "conflicting WikiTree ID") {
		t.Fatal("second WikiTree profile accepted", err)
	}
	if _, _, err := execute(t, "", append(base, "people", "edit", "I1", "--external-id", "https://www.familysearch.org/ark:/61903/1:1:TEST-123")...); ExitCode(err) != ExitUsage {
		t.Fatal("historical record accepted as a profile", err)
	}
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("conflict wrote")
	}
}

func TestImportReportsUnrelatedIdentityProblemsWithoutBlockingPreparation(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"broken","gramps_id":"I9","primary_name":{"first_name":"Unrelated"},"attribute_list":[{"type":"FamilySearch ID","value":"invalid"},{"type":"Ancestry ID","value":"100:1030:999"},{"type":"Ancestry ID","value":"101:1030:999"}]}`)
	branch, _ := importFixture(t)
	mappingPath := filepath.Join(t.TempDir(), "mapping.json")
	out := executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mappingPath)
	diagnostics := resource.List(out["identity_diagnostics"])
	if len(diagnostics) != 2 || diagnostics[0].Str("handle") != "broken" {
		t.Fatal("match omitted per-person diagnostics", out)
	}
	mapping, err := importplan.LoadMapping(t.Context(), mappingPath)
	if err != nil || len(mapping.IdentityDiagnostics) != 2 {
		t.Fatal("saved mapping omitted diagnostics", mapping.IdentityDiagnostics, err)
	}
	out = executeImport(t, base, "import", "prepare", branch, "--mapping", mappingPath, "--output", filepath.Join(t.TempDir(), "plan.json"))
	diagnostics = resource.List(out["identity_diagnostics"])
	if len(diagnostics) != 2 || diagnostics[0].Str("handle") != "broken" {
		t.Fatal("prepare omitted freshly read diagnostics", out)
	}
}

func TestImportPersistsExternalIDsAndReusesEditedPeopleWithoutPriorPlan(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	branch, bundle := importFixture(t, `CREATE TABLE FamilySearchTable(LinkID INTEGER, LinkType INTEGER, rmID INTEGER, fsID TEXT, TreeID TEXT); INSERT INTO FamilySearchTable VALUES(1,0,1,'TEST-123','');`)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mapping)
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--output", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	plan := mustImportPlan(t, planPath)
	handle := plan.Results["src_person_1"].Handle
	ids, err := resource.PersonExternalIdentities(fake.Record(resource.People, handle))
	if err != nil || len(ids) != 2 {
		t.Fatal("IDs not stored", ids, err)
	}
	executeImport(t, base, "people", "edit", handle, "--given", "Corrected Alice")
	for _, previous := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "later.json")
		args := []string{"import", "match", branch, "--output", path}
		if previous {
			args = append(args, "--mapping", planPath)
		}
		executeImport(t, base, args...)
		m, err := importplan.LoadMapping(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range m.Records {
			if row.Source == "person:1" && (row.Action != "existing" || row.Ref != handle || !row.Reused || row.Snapshot.Obj("primary_name").Str("first_name") != "Corrected Alice") {
				t.Fatal("corrected person not reused", row)
			}
		}
		if previous {
			second := filepath.Join(t.TempDir(), "later-plan.json")
			executeImport(t, base, "import", "prepare", branch, "--mapping", path, "--output", second)
			executeImport(t, base, "reconcile", "apply", second)
			if fake.Record(resource.People, handle).Obj("primary_name").Str("first_name") != "Corrected Alice" {
				t.Fatal("correction overwritten")
			}
		}
	}
	// Matching also works from FamilySearch alone, without the Ancestry key.
	for i := range bundle.Records {
		if bundle.Records[i].Ref == "person:1" {
			bundle.Records[i].Identities = bundle.Records[i].Identities[1:]
		}
	}
	fsBranch := filepath.Join(t.TempDir(), "familysearch.json")
	if err := writeNewJSON(fsBranch, bundle); err != nil {
		t.Fatal(err)
	}
	fsMatches := filepath.Join(t.TempDir(), "fs-matches.json")
	executeImport(t, base, "import", "match", fsBranch, "--output", fsMatches)
	m, err := importplan.LoadMapping(t.Context(), fsMatches)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range m.Records {
		if row.Source == "person:1" && row.Ref != handle {
			t.Fatal("FamilySearch identity not reused")
		}
	}
}

func TestImportRejectsDuplicateAndDisagreeingExternalIDs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, attrs string }{{"duplicate", `[{"type":"Ancestry ID","value":"100:1030:200"}]`}, {"disagreeing", `[{"type":"FamilySearch ID","value":"TEST-123"}]`}} {
		t.Run(tc.name, func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "people", `{"handle":"a","gramps_id":"I1","primary_name":{"first_name":"Unrelated"},"attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`)
			fake.SeedJSON(t, "people", `{"handle":"b","gramps_id":"I2","primary_name":{"first_name":"Other"},"attribute_list":`+tc.attrs+`}`)
			branch, _ := importFixture(t, `CREATE TABLE FamilySearchTable(LinkID INTEGER, LinkType INTEGER, rmID INTEGER, fsID TEXT, TreeID TEXT); INSERT INTO FamilySearchTable VALUES(1,0,1,'TEST-123','');`)
			start := len(fake.Requests())
			if _, _, err := execute(t, "", append(base, "import", "match", branch, "--create-unmatched", "--output", filepath.Join(t.TempDir(), "matches.json"))...); err == nil {
				t.Fatal("ambiguous IDs accepted")
			}
			if len(mutations(fake.Requests()[start:])) != 0 {
				t.Fatal("match wrote")
			}
		})
	}
}

func TestReviewedMappingCannotCreateDuplicateExternalIdentity(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"a","gramps_id":"I1","primary_name":{"first_name":"Unrelated"},"attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`)
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", path)
	m, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Records {
		if m.Records[i].Source == "person:1" {
			m.Records[i].Action = "create"
			m.Records[i].Ref = ""
		}
	}
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err = execute(t, "", append(base, "import", "prepare", branch, "--mapping", path, "--output", filepath.Join(t.TempDir(), "plan.json"))...)
	if err == nil || !strings.Contains(err.Error(), "already belongs") {
		t.Fatal("duplicate mapping accepted", err)
	}
}

func TestGenericPersonWritesRejectDuplicateExternalIdentity(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"a","gramps_id":"I1","primary_name":{"first_name":"Alice"},"attribute_list":[{"type":"FamilySearch ID","value":"TEST-123"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"b","gramps_id":"I2","primary_name":{"first_name":"Other"}}`)
	for _, args := range [][]string{{"people", "create", "--given", "Duplicate", "--input", `{"attribute_list":[{"type":"FamilySearch ID","value":"TEST-123"}]}`}, {"people", "edit", "I2", "--input", `{"attribute_list":[{"type":"FamilySearch ID","value":"TEST-123"}]}`}} {
		start := len(fake.Requests())
		if _, _, err := execute(t, "", append(base, args...)...); err == nil {
			t.Fatal("duplicate identity accepted")
		}
		if len(mutations(fake.Requests()[start:])) != 0 {
			t.Fatal("failed identity check wrote")
		}
	}
}

func TestImportMappingReuseRejectsIncompleteAndWrongTreePlans(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	branch, _ := importFixture(t)
	m := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", m)
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", m, "--output", planPath)
	if _, _, err := execute(t, "", append(base, "import", "match", branch, "--mapping", planPath, "--output", filepath.Join(t.TempDir(), "reused.json"))...); err == nil {
		t.Fatal("unfinished plan reused")
	}
	executeImport(t, base, "reconcile", "apply", planPath)
	plan := mustImportPlan(t, planPath)
	plan.Tree = "other-tree"
	path := filepath.Join(t.TempDir(), "wrong-tree.json")
	if err := writeNewJSON(path, plan); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "import", "match", branch, "--mapping", path, "--output", filepath.Join(t.TempDir(), "reused.json"))...); err == nil {
		t.Fatal("other tree reused")
	}
}

func TestReconciliationRejectsDuplicatePlannedExternalIDs(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	start := len(fake.Requests())
	input := `{"operations":[{"type":"person","key":"a","input":{"primary_name":{"first_name":"Alice"},"attribute_list":[{"type":"FamilySearch ID","value":"TEST-123"}]}},{"type":"person","key":"b","input":{"primary_name":{"first_name":"Other"},"attribute_list":[{"type":"FamilySearch ID","value":"TEST-123"}]}}]}`
	if _, _, err := execute(t, "", append(base, "reconcile", "prepare", "--input", input, "--output", filepath.Join(t.TempDir(), "plan.json"))...); err == nil {
		t.Fatal("duplicate planned identity accepted")
	}
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("preparation wrote")
	}
	count := 0
	for _, request := range fake.Requests()[start:] {
		if request.Path == "/api/people/" && request.Query.Get("keys") == "handle,attribute_list" {
			count++
		}
	}
	if count != 1 {
		t.Fatal("identity index not shared", fake.Requests()[start:])
	}
}
