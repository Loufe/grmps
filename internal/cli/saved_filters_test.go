package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/lock"
)

type savedFilterServer struct {
	mu             sync.Mutex
	catalog        resource.Object
	writes         int
	reject         int
	mode, lockPath string
}

func newSavedFilterServer(t *testing.T) (*savedFilterServer, []string) {
	t.Helper()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "fake")
	state := &savedFilterServer{}
	if err := jsoninput.Decode([]byte(`{"people":{"filters":[],"rules":[{"rule":"MatchIdOf","labels":["ID:"],"types":[{"type":"id","namespace":"Person"}],"unknown":9007199254740993},{"rule":"MatchesFilter","labels":["Filter name:"],"types":[{"type":"filter","namespace":"Person"}]}]}}`), &state.catalog); err != nil {
		t.Fatal(err)
	}
	sessionPath := filepath.Join(t.TempDir(), "session.json")
	state.lockPath = testSharedWriteLockPath(t)
	srv := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			switch r.URL.Path {
			case "/api/users/-/":
				testcheck.Check(t).Result(fmt.Fprint(w, `{"tree":"synthetic","role":4}`))
			case "/api/filters/":
				data, _ := resource.Encode(state.catalog)
				testcheck.Check(t).Result(w.Write(data))
			case "/api/people/":
				if r.URL.Query().Get("rules") == "" {
					t.Error("native validation omitted rules")
				}
				testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
			default:
				http.Error(w, "unexpected read", 500)
			}
			return
		}
		state.writes++
		if release, err := lock.Write(context.Background(), state.lockPath, lock.Owner{}, 0, nil); err == nil {
			release()
			t.Error("filter write did not hold shared write lock")
		}
		if state.reject != 0 {
			http.Error(w, "permission or capability rejection", state.reject)
			return
		}
		var filter resource.Object
		if r.Method != "DELETE" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			if err := jsoninput.Decode(body, &filter); err != nil {
				t.Error(err)
			}
		} else {
			filter = resource.Object{"name": strings.TrimPrefix(r.URL.Path, "/api/filters/people/")}
		}
		group := state.catalog.Obj("people")
		filters := []resource.Object{}
		for _, current := range resource.List(group["filters"]) {
			remove := current.Str("name") == filter.Str("name")
			if r.Method == "DELETE" && r.URL.Query().Has("force") {
				for _, rule := range resource.List(current["rules"]) {
					values, _, _ := rule.ArrayField("values")
					for _, value := range values {
						if value == filter.Str("name") {
							remove = true
						}
					}
				}
			}
			if !remove {
				filters = append(filters, current)
			}
		}
		if r.Method != "DELETE" {
			if state.mode == "bad readback" {
				filter["comment"] = "server changed it"
			}
			filters = append(filters, filter)
		}
		group["filters"] = filters
		copy, err := resource.Clone(state.catalog)
		if err != nil {
			t.Error(err)
		}
		state.catalog = copy
		if state.mode == "lost response" {
			http.Error(w, "response lost after commit", 500)
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"native write"}`))
	}))
	t.Cleanup(srv.Close)
	return state, []string{"--url", srv.URL, "--config", sessionPath}
}

func TestSavedFilterCLIReadbackNoopsAndReviewedCascade(t *testing.T) {
	t.Parallel()
	state, base := newSavedFilterServer(t)
	rules := `{"rules":[{"name":"MatchIdOf","values":[9007199254740993]}]}`
	preview := executeImport(t, base, "filters", "create", "person", "Research", "--filter-rules", rules, "--dry-run")
	if state.writes != 0 || preview.Str("review_hash") == "" || preview["changed"] != true {
		t.Fatal(preview)
	}
	_, diagnostic, err := execute(t, "", append(base, "--error-format", "json", "filters", "create", "people", "Research", "--filter-rules", rules, "--expect", strings.Repeat("0", 64))...)
	var report resource.Object
	if err == nil || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "stale_review" || state.writes != 0 {
		t.Fatal("saved-filter expect mismatch was not a stale review", diagnostic, err)
	}
	created := executeImport(t, base, "filters", "create", "people", "Research", "--filter-rules", rules, "--expect", preview.Str("review_hash"))
	if created["verified"] != true || created.Str("outcome") != "created" || state.writes != 1 {
		t.Fatal(created)
	}
	values, _, _ := resource.List(created.Obj("result").Obj("filter")["rules"])[0].ArrayField("values")
	if values[0] != "9007199254740993" {
		t.Fatal("exact number changed", created)
	}
	state.mu.Lock()
	resource.FindSavedFilter(state.catalog, "people", "Research")["future"] = "retained evidence"
	state.mu.Unlock()
	edited := executeConfirmedImport(t, base, "filters", "edit", "people", "Research", "--comment", "Updated", "--result", "record")
	if edited.Str("future") != "retained evidence" || edited.Str("comment") != "Updated" || state.writes != 2 {
		t.Fatal("edit lost native metadata", edited)
	}
	if result := executeConfirmedImport(t, base, "filters", "edit", "people", "Research", "--comment", "Updated"); result.Str("outcome") != "unchanged" || state.writes != 2 {
		t.Fatal("no-op wrote", result)
	}
	executeConfirmedImport(t, base, "filters", "create", "people", "Dependent", "--filter-rules", `{"rules":[{"name":"MatchesFilter","values":["Research"]}]}`)
	start := state.writes
	for _, flags := range [][]string{{}, {"--cascade"}} {
		if _, _, err := execute(t, "", append(append(base, "filters", "delete", "people", "Research"), flags...)...); err == nil || state.writes != start {
			t.Fatal("unreviewed cascade wrote", flags, err)
		}
	}
	preview = executeImport(t, base, "filters", "delete", "people", "Research", "--cascade", "--dry-run")
	if len(resource.List(preview["removed"])) != 2 {
		t.Fatal("cascade omitted dependent", preview)
	}
	deleted := executeImport(t, base, "filters", "delete", "people", "Research", "--cascade", "--expect", preview.Str("review_hash"))
	if deleted["verified"] != true || deleted.Str("outcome") != "deleted" || len(resource.List(deleted["affected"])) != 2 {
		t.Fatal(deleted)
	}
	if repeat := executeConfirmedImport(t, base, "filters", "delete", "people", "Research"); repeat.Str("outcome") != "unchanged" || state.writes != start+1 {
		t.Fatal("repeat deletion wrote", repeat)
	}
}

func TestSavedFilterConflictChecksAndFailureRecovery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"changed", "lost response", "lost response text", "bad readback", "permission", "multi-tree"} {
		t.Run(mode, func(t *testing.T) {
			state, base := newSavedFilterServer(t)
			args := confirmedArgs(t, base, "filters", "create", "people", "Research", "--filter-rules", `{"rules":[{"name":"MatchIdOf","values":["I1"]}]}`, "--error-format", "json")
			state.mode = strings.TrimSuffix(mode, " text")
			if mode == "changed" {
				state.mu.Lock()
				state.catalog.Obj("people")["future"] = "changed after review"
				state.mu.Unlock()
			}
			switch mode {
			case "permission":
				state.reject = 403
			case "multi-tree":
				state.reject = 405
			}
			if mode == "lost response text" {
				args = append(args, "--format", "text")
			}
			out, diagnostic, err := execute(t, "", append(base, args...)...)
			if err == nil {
				t.Fatal("failure accepted", mode, out)
			}
			if mode == "changed" {
				if state.writes != 0 || !strings.Contains(err.Error(), "changed") {
					t.Fatal("stale catalog wrote", state.writes, err)
				}
				return
			}
			if mode == "lost response text" {
				if state.writes != 1 || !strings.Contains(out, "Intended change: people Research") || !strings.Contains(out, "Recovery (") {
					t.Fatal("saved filter failure lost its intended change or recovery instructions", out)
				}
				return
			}
			var receipt, reported resource.Object
			if state.writes != 1 || jsoninput.Decode([]byte(out), &receipt) != nil || jsoninput.Decode([]byte(diagnostic), &reported) != nil {
				t.Fatal("failure receipt missing or request repeated", out, diagnostic, state.writes)
			}
			want := "uncertain"
			if state.reject != 0 {
				want = "unchanged"
			}
			if receipt.Str("outcome") != want || reported.Str("outcome") != want || receipt["verified"] != false {
				t.Fatal("wrong write outcome", receipt, reported)
			}
			if want == "uncertain" && !strings.Contains(out, "Research") {
				t.Fatal("uncertain write lost recovery name", out)
			}
			if mode == "multi-tree" && !strings.Contains(err.Error(), "multi-tree") {
				t.Fatal("capability failure unclear", err)
			}
		})
	}
}

func TestSavedFilterDeletionBlocksCrossNamespaceDependentsAndCycles(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"cross namespace", "cycle"} {
		t.Run(mode, func(t *testing.T) {
			state, base := newSavedFilterServer(t)
			executeConfirmedImport(t, base, "filters", "create", "people", "Base", "--filter-rules", `{"rules":[{"name":"MatchIdOf","values":["I1"]}]}`)
			if mode == "cycle" {
				executeConfirmedImport(t, base, "filters", "create", "people", "Dependent", "--filter-rules", `{"rules":[{"name":"MatchesFilter","values":["Base"]}]}`)
				state.mu.Lock()
				resource.FindSavedFilter(state.catalog, "people", "Base")["rules"] = []any{map[string]any{"name": "MatchesFilter", "values": []any{"Dependent"}, "regex": false}}
				state.mu.Unlock()
			} else {
				var group resource.Object
				if err := jsoninput.Decode([]byte(`{"filters":[{"name":"Cross","comment":"","function":"and","invert":false,"rules":[{"name":"CrossRule","values":["Base"],"regex":false}]}],"rules":[{"rule":"CrossRule","labels":["Person filter:"],"types":[{"type":"filter","namespace":"Person"}]}]}`), &group); err != nil {
					t.Fatal(err)
				}
				state.mu.Lock()
				state.catalog["events"] = map[string]any(group)
				state.mu.Unlock()
			}
			start := state.writes
			preview := executeImport(t, base, "filters", "delete", "people", "Base", "--cascade", "--dry-run")
			if preview["can_apply"] != false || len(preview["blockers"].([]any)) == 0 {
				t.Fatal("unsafe native dependency graph accepted", preview)
			}
			if _, _, err := execute(t, "", append(base, "filters", "delete", "people", "Base", "--cascade", "--expect", preview.Str("review_hash"))...); err == nil || state.writes != start {
				t.Fatal("blocked cascade sent a deletion", mode, state.writes, err)
			}
		})
	}
}

func TestSavedFilterRuleInputErrorsAreUsageErrors(t *testing.T) {
	t.Parallel()
	state, base := newSavedFilterServer(t)
	for _, input := range []string{
		`{"namespace":"Person","rules":[{"name":"MatchIdOf","values":["I1"]}]}`,
		`{"invert":"yes","rules":[{"name":"MatchIdOf","values":["I1"]}]}`,
		`{"rules":[{"name":"MatchIdOf","values":["I1"],"regex":"yes"}]}`,
		`{"rules":[{"name":"MatchIdOf","values":[]}]}`,
		`{"rules":[{"name":"Absent","values":["I1"]}]}`,
		`{"rules":[{"name":"MatchesFilter","values":["Absent"]}]}`,
	} {
		_, diagnostic, err := execute(t, "", append(base, "--error-format", "json", "filters", "create", "people", "Research", "--input", input, "--dry-run")...)
		var report resource.Object
		if ExitCode(err) != ExitUsage || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "invalid_input" || state.writes != 0 {
			t.Fatal("saved-filter rule input error was not a usage error", input, ExitCode(err), diagnostic)
		}
	}
}
