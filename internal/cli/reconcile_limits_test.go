package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestReconciliationPlanLimitsRefuseOversizedPlansBeforeSavingOrWriting(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	path := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","input":{"title":"First"}},{"type":"source","input":{"title":"Second"}}]}`
	out, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path, "--max-record-changes", "1")...)
	var report resource.Object
	if err == nil || jsoninput.Decode([]byte(out), &report) != nil || report.Obj("work").Str("record_changes") != "2" || report["ready"] != false {
		t.Fatal("oversized preparation lost actual total", out, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || len(mutations(fake.Requests())) != 0 {
		t.Fatal("oversized preparation saved or wrote a prefix", err)
	}
	executeImport(t, base, "reconcile", "prepare", "--input", input, "--output", path, "--max-record-changes", "2")
	before, _ := os.ReadFile(path)
	requests := len(fake.Requests())
	out, _, err = execute(t, "", append(base, "reconcile", "apply", path, "--dry-run", "--batch-size", "1", "--max-record-changes", "1")...)
	if err == nil || jsoninput.Decode([]byte(out), &report) != nil || report.Obj("work").Str("record_changes") != "2" || len(fake.Requests()) != requests {
		t.Fatal("offline apply cap lost total or contacted server", out, err)
	}
	out, _, err = execute(t, "", append(base, "reconcile", "apply", path, "--max-record-changes", "1")...)
	if err == nil || jsoninput.Decode([]byte(out), &report) != nil || report.Obj("work").Str("record_changes") != "2" || report.Obj("limits").Str("max_record_changes") != "1" {
		t.Fatal("refused foreground apply lost its total or effective cap", out, err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || len(mutations(fake.Requests())) != 0 {
		t.Fatal("refused limit checks changed the plan or wrote records")
	}
}

func TestPlanLimitFlagsValidateBeforeLogin(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, args := range [][]string{
		{"reconcile", "prepare", "--input", `{}`, "--output", "unused.json", "--max-record-changes", "-1"},
		{"reconcile", "apply", "missing.json", "--max-image-uploads", "-1"},
		{"import", "prepare", "missing.json", "--mapping", "missing.json", "--dry-run", "--max-record-changes", "-1"},
	} {
		if _, _, err := execute(t, "", args...); err == nil || !strings.Contains(err.Error(), "must be nonnegative") {
			t.Fatal("invalid cap reached session setup", args, err)
		}
	}
}

func TestWriteLimitsDefaultFromEnvironmentAndFlagsOverrideThem(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","citation_list":[]}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","citation_list":[]}`)
	setEnv(t, "GRAMPS_MAX_RECORD_CHANGES", "2")
	file := filepath.Join(t.TempDir(), "scan.jpg")
	if err := os.WriteFile(file, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "media", "upload", file, "--to", "person:I1", "--to", "event:E1/media_list")...); err == nil || !strings.Contains(err.Error(), "--max-record-changes 2") || len(mutations(server.Requests())) != 0 {
		t.Fatal("environment limit allowed an oversized upload", err)
	}
	create := append(slices.Clone(base), "citations", "create", "--input", `{"page":"p. 1"}`, "--source", "S1", "--to", "person:I1", "--to", "event:E1")
	if _, _, err := execute(t, "", create...); err == nil || !strings.Contains(err.Error(), "--max-record-changes 2") || len(mutations(server.Requests())) != 0 {
		t.Fatal("environment limit allowed an oversized write", err)
	}
	if _, _, err := execute(t, "", append(create, "--max-record-changes", "3")...); err != nil || len(mutations(server.Requests())) != 3 {
		t.Fatal("flag did not override the environment limit", err)
	}
	setEnv(t, "GRAMPS_MAX_RECORD_CHANGES", "many")
	if _, _, err := execute(t, "", append(base, "people", "list")...); err == nil || !strings.Contains(err.Error(), "GRAMPS_MAX_RECORD_CHANGES must be a nonnegative integer") {
		t.Fatal("invalid environment limit accepted", err)
	}
}
