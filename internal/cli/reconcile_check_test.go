package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func checkPlan(t *testing.T, base []string, file string) (resource.Object, error) {
	t.Helper()
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	out, _, checkErr := execute(t, "", append(base, "reconcile", "check", file)...)
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("read-only check changed the plan file", err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatalf("check did not return its structured report: %s, %v", out, checkErr)
	}
	return result, checkErr
}

func TestReconcileCheckInspectsReadyAndCompletedPlansWithoutWrites(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria"},"citation_list":[]}`)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register","future":9007199254740993}`)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"citation","key":"entry","input":{"source_handle":"S1","page":"42"},"to":["person:I1"]}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	result, err := checkPlan(t, base, file)
	steps, guards := resource.List(result["steps"]), resource.List(result["guards"])
	if err != nil || result["ready"] != true || result["complete"] != true || len(steps) != 2 || steps[0].Str("state") != "ready" || steps[1].Str("state") != "ready" || len(guards) != 1 || guards[0].Str("handle") != "s1" || guards[0].Str("state") != "verified" || len(mutations(fake.Requests())) != 0 {
		t.Fatal("ready check changed records or omitted preconditions", result, err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err != nil {
		t.Fatal(err)
	}
	start := len(fake.Requests())
	result, err = checkPlan(t, base, file)
	steps = resource.List(result["steps"])
	if err != nil || result["ready"] != true || steps[0].Str("state") != "completed" || steps[1].Str("state") != "completed" || result.Obj("results").Obj("entry").Str("gramps_id") == "" || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("completed check wrote or discarded result IDs", result, err)
	}
}

func TestReconcileCheckReportsUnrecordedCommittedCreateWithoutSaving(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	var fail atomic.Bool
	var lost unreadableAfterLoss
	fail.Store(true)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if lost.refuse(w, r) {
			return
		}
		if r.Method == "POST" && fail.Swap(false) {
			next(httptest.NewRecorder(), r)
			lost.lose("/api/sources/")
			http.Error(w, "response lost after commit", http.StatusInternalServerError)
			return
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","key":"register","input":{"title":"Register"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err == nil {
		t.Fatal("lost create response unexpectedly succeeded")
	}
	start := len(fake.Requests())
	result, err := checkPlan(t, base, file)
	if err != nil || result["ready"] != true || result.Str("completed") != "0" || resource.List(result["steps"])[0].Str("state") != "applied" || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("check replayed or saved an uncertain creation", result, err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err != nil || len(mutations(fake.Requests()[start:])) != 0 || len(fake.Records(resource.Sources)) != 1 {
		t.Fatal("resume repeated the checked creation", err)
	}
}

func TestNoOpPrimarySelectionIsGuardedAgainstLaterChanges(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth"}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":0,"event_ref_list":[{"ref":"e1","role":"Primary","_class":"EventRef"}]}`)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"event_links":[{"input":{"role":"Primary"},"primary":"birth","to":"person:I1"}],"ref":"E1","type":"event"}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Steps) != 0 || len(plan.Guards) != 2 {
		t.Fatal("no-op references were not retained", plan, err)
	}
	changed := fake.Record(resource.Events, "e1")
	changed["type"] = "Death"
	fake.Seed(t, "events", changed)
	result, err := checkPlan(t, base, file)
	if err == nil || result["ready"] != false || result["complete"] != true || !strings.Contains(err.Error(), "(field Type)") || len(mutations(fake.Requests())) != 0 {
		t.Fatal("no-op selected event silently changed", result, err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err == nil || len(mutations(fake.Requests())) != 0 {
		t.Fatal("apply ignored its no-op reference guard", err)
	}
}

func TestReconcileCheckAndApplyRefuseChangedGuardBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"citation","input":{"source_handle":"S1","page":"42"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	changed := fake.Record(resource.Sources, "s1")
	changed["title"] = "Intervening edit"
	fake.Seed(t, "sources", changed)
	result, err := checkPlan(t, base, file)
	if err == nil || result["ready"] != false || resource.List(result["steps"])[0].Str("state") != "ready" || resource.List(result["guards"])[0].Str("state") != "conflict" {
		t.Fatal("guard drift not distinguished from a ready creation", result, err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err == nil || len(mutations(fake.Requests())) != 0 {
		t.Fatal("guard checked only after writing", err)
	}
	changed["title"] = "Register"
	fake.Seed(t, "sources", changed)
	start := len(fake.Requests())
	executeImport(t, base, "reconcile", "apply", file)
	reads := 0
	for _, r := range fake.Requests()[start:] {
		if r.Query.Get("handles") == "s1" {
			reads++
		}
	}
	if reads != 1 {
		t.Fatalf("apply without uploads made %d source guard reads", reads)
	}
}

func TestReconcileCheckReportsLaterPendingConflicts(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","gender":2}`)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","input":{"title":"Register"}},{"type":"person","ref":"I1","input":{"gender":"female"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	changed := fake.Record(resource.People, "p1")
	changed["future"] = "Intervening edit"
	fake.Seed(t, "people", changed)
	result, err := checkPlan(t, base, file)
	steps := resource.List(result["steps"])
	if err == nil || result["complete"] != true || result["ready"] != false || len(steps) != 2 || steps[0].Str("state") != "ready" || steps[1].Str("state") != "conflict" || len(mutations(fake.Requests())) != 0 {
		t.Fatal("check did not inspect pending originals before execution", result, err)
	}
}

func TestReconcileCheckPreservesHTTPFailureAndMarksIncomplete(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	var blocked atomic.Bool
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if blocked.Load() && strings.HasPrefix(r.URL.Path, "/api/sources/") {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","input":{"title":"Register"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	blocked.Store(true)
	out, diagnostic, err := execute(t, "", append(base, "reconcile", "check", file, "--error-format", "json")...)
	var result, failure resource.Object
	if err == nil || jsoninput.Decode([]byte(out), &result) != nil || jsoninput.Decode([]byte(diagnostic), &failure) != nil || result["complete"] != false || result["ready"] != false || failure.Obj("error").Str("code") != "forbidden" || len(mutations(fake.Requests())) != 0 {
		t.Fatal("incomplete check obscured HTTP permissions or wrote records", out, diagnostic, err)
	}
}
