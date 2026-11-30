package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestReconciliationPlansReferencesAndResumesUncertainCreate(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria","citation_list":[],"future":9007199254740993},"future":"keep"}`)
	var fail, lost atomic.Bool
	fail.Store(true)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == "POST" && r.URL.Path == "/api/citations/" && fail.Swap(false) {
			recorder := httptest.NewRecorder()
			next(recorder, r)
			lost.Store(true)
			http.Error(w, "response lost after commit", 500)
			return
		}
		if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/citations/") && lost.Swap(false) {
			// Resolving the lost response cannot read the record either.
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		next(w, r)
	})
	planFile := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","key":"register","input":{"title":"Parish register"}},{"type":"citation","key":"evidence","input":{"source_handle":"$register","page":"Folio 12"}},{"type":"person","ref":"I1","input":{"primary_name":{"citation_list":["$evidence"]}}}]}`
	out, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", planFile)...)
	if err != nil || len(mutations(fake.Requests())) != 0 {
		t.Fatalf("prepare: %s %v", out, err)
	}
	plan := loadPreparedReferencePlan(t, planFile)
	failed, diagnostic, err := execute(t, "", append(base, "reconcile", "apply", planFile, "--batch-size", "1", "--error-format", "json")...)
	assertUncertainCreateRecovery(t, failed, diagnostic, err, plan.Results["evidence"].Handle)
	plan, err = reconcile.Load(t.Context(), planFile)
	if err != nil || plan.Completed != 1 || len(fake.Records(resource.Citations)) != 1 {
		t.Fatal(plan, err)
	}
	out, _, err = execute(t, "", append(base, "reconcile", "apply", planFile, "--batch-size", "1")...)
	if err != nil || !strings.Contains(out, `"completed":3`) || len(fake.Records(resource.Sources)) != 1 || len(fake.Records(resource.Citations)) != 1 {
		t.Fatalf("resume: %s %v", out, err)
	}
	person := fake.Record(resource.People, "p1")
	if person.Str("future") != "keep" || person.Obj("primary_name").Str("future") != "9007199254740993" || person.Obj("primary_name")["citation_list"].([]any)[0] != plan.Steps[1].After.Str("handle") {
		t.Fatal(person)
	}
	start := len(fake.Requests())
	out, _, err = execute(t, "", append(base, "reconcile", "apply", planFile, "--batch-size", "1")...)
	if err != nil || len(mutations(fake.Requests()[start:])) != 0 || !strings.Contains(out, `"outcome":"unchanged"`) {
		t.Fatal("completed plan resent writes", err)
	}
	plan.Server = "https://other.invalid/api/"
	savePlan(t, planFile, plan)
	start = len(fake.Requests())
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", planFile, "--batch-size", "1")...); err == nil || !strings.Contains(err.Error(), "different server") || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("foreign server binding ignored")
	}
	for _, bad := range []string{`{"operations":[{"type":"source","reference":"S1","input":{"title":"Typo"}}]}`, `{"operations":[{"type":"citation","input":{"source_handle":"$future"}}]}`, `{"operations":[{"type":"person","ref":"I1","input":{"gender":"male"}},{"type":"person","ref":"I1","input":{"gender":"female"}}]}`} {
		if _, _, err := execute(t, bad, append(base, "reconcile", "prepare", "--input", "@-", "--output", filepath.Join(t.TempDir(), "bad.json"))...); err == nil {
			t.Fatal("invalid plan accepted", bad)
		}
	}
}

func savePlan(t *testing.T, path string, plan planmodel.Reconciliation) {
	t.Helper()
	data, err := resource.Encode(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func loadPreparedReferencePlan(t *testing.T, planFile string) planmodel.Reconciliation {
	t.Helper()
	info, err := os.Stat(planFile)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("plan is not private")
	}
	plan, err := reconcile.Load(t.Context(), planFile)
	if err != nil || len(plan.Steps) != 3 || plan.Steps[1].After.Str("source_handle") != plan.Steps[0].After.Str("handle") {
		t.Fatalf("aliases: %v %v", plan, err)
	}
	return plan
}

func assertUncertainCreateRecovery(t *testing.T, failed, diagnostic string, err error, evidenceHandle string) {
	t.Helper()
	var receipt resource.Object
	if err == nil || !strings.Contains(err.Error(), "same plan file") || jsoninput.Decode([]byte(failed), &receipt) != nil || receipt.Str("outcome") != "uncertain" || len(resource.List(receipt["affected"])) != 2 || receipt.Obj("details").Obj("next_record").Str("handle") != evidenceHandle || resource.List(receipt["affected"])[0].Str("gramps_id") == "" {
		t.Fatalf("uncertain create lacked recovery: %v", err)
	}
	diffs := resource.List(receipt["diff"])
	if receipt["diff_complete"] != false || len(diffs) != 2 || diffs[0].Str("type") != "source" || diffs[0].Str("action") != "created" || diffs[0]["uncertain"] != nil || diffs[1].Str("type") != "citation" || diffs[1]["uncertain"] != true {
		t.Fatal("lost creation response omitted the stored prefix or claimed a complete diff", receipt)
	}
	var failure resource.Object
	if jsoninput.Decode([]byte(diagnostic), &failure) != nil || failure.Obj("error").Str("code") != "server" || failure.Obj("details").Obj("next_record").Str("handle") != evidenceHandle || failure.Obj("details")["saved_progress"] != true {
		t.Fatal("JSON failure omitted recovery progress", diagnostic)
	}
}
