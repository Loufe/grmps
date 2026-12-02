package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestVerificationNativeIssuesFiltersAndPolicy(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	var posts atomic.Int32
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/trees/-/verify":
			posts.Add(1)
			if r.URL.Query().Has("unknown") {
				w.WriteHeader(http.StatusUnprocessableEntity)
				testcheck.Check(t).Result(fmt.Fprint(w, `{"error":{"code":422,"message":"unknown: Unknown field."}}`))
				return
			}
			if r.URL.Query().Get("oldage") != "100" || r.URL.Query().Get("estimate_age") != "true" || r.URL.Query().Get("invdate") != "false" {
				t.Error("native thresholds changed", r.URL.Query())
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"verify-job"}}`))
		case "GET /api/tasks/verify-job":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"verify-job","state":"SUCCESS","result_object":[{"severity":"error","object_type":"Person","object_handle":"p","object_id":"I1","name":"Person","message":"Birth after death","rule_id":5,"rule_params":[9007199254740993],"unknown":"retained"},{"severity":"warning","object_type":"Family","object_handle":"f","object_id":"F1","message":"Family order","rule_id":9}]}`))
		default:
			t.Errorf("verification sent unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	config := filepath.Join(t.TempDir(), "session")
	release, err := lock.Write(t.Context(), testSharedWriteLockPath(t), lock.Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	base := []string{"--url", server.URL, "--config", config, "--lock-timeout", "0", "tree", "verify", "--max-age-at-death", "100", "--estimate-age", "--invalid-dates=false"}
	out, _, err := execute(t, "", base...)
	if err != nil || !strings.Contains(out, `"job_id":"verify-job"`) || strings.Contains(out, `"issues"`) {
		t.Fatal("default dispatch waited", out, err)
	}
	out, _, err = execute(t, "", append(append([]string{}, base...), "--severity", "error", "--type", "person", "--rule", "5", "--fail-on", "error")...)
	if err == nil || !strings.Contains(out, `"count":1`) || !strings.Contains(out, `"total":2`) || !strings.Contains(out, "9007199254740993") || !strings.Contains(out, "retained") || !strings.Contains(out, `"object_id":"I1"`) {
		t.Fatal("native issue/filter/policy lost", out, err)
	}
	commandText(t, base, []string{"--severity", "error", "--type", "person", "--rule", "5"},
		"Tree:", "verify-job", "Errors:", "Findings (1)", "I1", "Birth after death", "1 of 2 findings selected")
	// The server rejects unknown option names; its 422 is invalid input.
	if _, _, err := execute(t, "", append(append([]string{}, base...), "--option", "unknown=1")...); ExitCode(err) != ExitUsage || posts.Load() != 4 {
		t.Fatal("server option rejection lost its input category", err, posts.Load())
	}
}

func TestMissingMediaUsesNativeCompletenessAndOwners(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("inspection sent a write")
		}
		switch r.URL.Path {
		case "/api/media/":
			w.Header().Set("X-Total-Count", "1")
			if r.URL.Query().Get("handles") == "m" && r.URL.Query().Get("backlinks") == "true" {
				// Owners come from one batched backlink read per page.
				testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"m","backlinks":{"people":["p"]}}]`))
				return
			}
			if r.URL.Query().Get("filemissing") != "true" {
				t.Error("omitted native missing-file check")
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"m","gramps_id":"O1","path":"missing.png","checksum":"sum","mime":"image/png","desc":"Evidence image"}]`))
		case "/api/people/":
			w.Header().Set("X-Total-Count", "1")
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Owner"},"media_list":[{"ref":"m","rect":[10,20,30,40],"citation_list":["c"],"unknown":"crop evidence"}]}]`))
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	out, _, err := execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "session"), "media", "missing", "--fail-if-missing")
	if err == nil || !strings.Contains(out, `"complete":true`) || !strings.Contains(out, "crop evidence") || !strings.Contains(out, "missing.png") || !strings.Contains(out, `"checksum":"sum"`) || !strings.Contains(out, `"name":"Owner"`) {
		t.Fatal("missing-media details/failure policy lost", out, err)
	}
	commandText(t, []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "session")},
		[]string{"media", "missing"}, "Unique paths:", "Missing originals (1)", "O1", "missing.png", "Owners (1)", "people I1", "Owner")
}

func TestTreeVerifyOptionsTextView(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	commandText(t, base, []string{"tree", "verify-options"}, "Gramps Web API:", "Verification options (", "invdate")
}
