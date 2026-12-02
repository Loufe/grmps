package cli

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/nativeimportfixture"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/native"
)

func nativeImportServer(t *testing.T) ([]string, *nativeimportfixture.Fixture, string) {
	t.Helper()
	cleanEnvironment(t)
	fixture := nativeimportfixture.New(t)
	path := filepath.Join(t.TempDir(), "session.json")
	if err := config.Save(path, config.Config{URL: fixture.URL, Username: "Alice", Tokens: gramps.Tokens{Access: fixture.Token}}); err != nil {
		t.Fatal(err)
	}
	return []string{"--url", fixture.URL, "--config", path}, fixture, fixture.File
}

func TestNativeImportReceiptCommands(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"queued", "uncertain"} {
		t.Run(mode, func(t *testing.T) {
			base, fixture, file := nativeImportServer(t)
			review := executeImport(t, base, "tree", "restore", file, "--target-tree", "one", "--dry-run")
			fixture.Mu.Lock()
			if mode == "uncertain" {
				fixture.Reject = http.StatusInternalServerError
			}
			fixture.Mu.Unlock()
			path := filepath.Join(t.TempDir(), "restore.json")
			out, _, err := execute(t, "", append(base, "tree", "restore", file, "--target-tree", "one", "--expect", review.Str("review_hash"), "--receipt", path, "--wait=false")...)
			var result resource.Object
			if decodeErr := jsoninput.Decode([]byte(out), &result); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			outcome := "started"
			if mode == "uncertain" {
				outcome = "uncertain"
			}
			if (err != nil) != (mode == "uncertain") || result.Str("outcome") != outcome || result["verified"] != false {
				t.Fatal("native dispatch output", result, err)
			}
			shown := executeImport(t, base, "receipt", "show", path)
			if shown.Str("state") != map[string]string{"queued": "running", "uncertain": "uncertain"}[mode] {
				t.Fatal("offline receipt output", shown)
			}
			fixture.Mu.Lock()
			fixture.State, fixture.Restored = "SUCCESS", true
			fixture.Mu.Unlock()
			args := append(slices.Clone(base), "receipt", "verify", path)
			if mode == "uncertain" {
				args = append(args, "--no-active-job")
			}
			verified := executeImport(t, args)
			if verified["verified"] != true || verified.Obj("result").Obj("verification")["records_match_backup"] != true {
				t.Fatal("native recovery output", verified)
			}
		})
	}
}

func TestNativeReceiptOfflineInspectionPreservesTerminalDetails(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	server := grampsfake.New(t)
	defer func() {
		if requests := server.Requests(); len(requests) != 0 {
			t.Error("offline inspection contacted the server", requests)
		}
	}()
	var status resource.Object
	if err := jsoninput.DecodeStrict([]byte(`{"task_id":"failed-job","state":"FAILURE","info":{"reason":"old-state conflict","exact":9007199254740993},"result_object":[9007199254740993]}`), &status); err != nil {
		t.Fatal(err)
	}
	plan := native.ImportPlan{Input: native.ImportInput{Operation: "restore", Extension: "gramps", TargetTree: "one"}}
	path := filepath.Join(t.TempDir(), "receipt.json")
	receipt, err := native.NewImportReceipt(path, plan, native.ReceiptFailed)
	if err != nil {
		t.Fatal(err)
	}
	receipt.JobID, receipt.JobStatus, receipt.JobObserved, receipt.ObservationError = "failed-job", status, time.Now().UTC(), "job failed"
	if err := receipt.Save(); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []bool{false, true} {
		args := []string{"--url", server.URL, "receipt", "show", path}
		if raw {
			args = append(args, "--result", "record")
		}
		out, _, err := execute(t, "", args...)
		var value resource.Object
		if err != nil || jsoninput.DecodeStrict([]byte(out), &value) != nil || value.Obj("native").Obj("job_status").Obj("info").Str("exact") != "9007199254740993" || value.Obj("native").Str("observation_error") != "job failed" || value.Obj("native").Str("job_observed") == "" || value.Str("state") != "failed" {
			t.Fatal("offline inspection lost terminal job evidence", value, err)
		}
	}
}

func TestImportFileChecksImporterBeforeBaseline(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	token := setupJWT("fake-tree")
	server.AcceptTokens(token)
	setEnv(t, "GRAMPS_TOKEN", token)
	server.Override("GET /api/importers/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"extension":"gramps"}]`))
	})
	file := filepath.Join(t.TempDir(), "input.csv")
	testcheck.Require(t).Error(os.WriteFile(file, []byte("synthetic upload"), 0600))
	_, _, err := execute(t, "", append(base, "import", "file", file, "--extension", "csv", "--target-tree", "fake-tree", "--dry-run")...)
	calls := requestCalls(server.Requests())
	if err == nil || !strings.Contains(err.Error(), `no "csv" importer`) || calls[len(calls)-1] != "GET /api/importers/" {
		t.Fatal("missing importer was found only after the tree baseline", err, calls)
	}
}

func TestLostImportPreviewWasOnlyAbandoned(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"import", "restore"} {
		t.Run(action, func(t *testing.T) {
			server, base := recordServer(t)
			token := setupJWT("fake-tree")
			server.AcceptTokens(token)
			setEnv(t, "GRAMPS_TOKEN", token)
			// The server names a dry run's job like a real one's (api/tasks.py:432,488).
			name, args := "import_file", []string{"import", "file", "--extension", "gramps"}
			if action == "restore" {
				name, args = "restore_backup", []string{"tree", "restore"}
			}
			server.Override("GET /api/importers/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
				testcheck.Check(t).Result(fmt.Fprint(w, `[{"extension":"gramps"}]`))
			})
			preview := func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
				if r.URL.Query().Get("dry_run") != "true" {
					t.Error("preview dispatched a real import", r.URL)
				}
				w.WriteHeader(http.StatusAccepted)
				testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"t1"}}`))
			}
			server.Override("POST /api/importers/{extension}/file", preview)
			server.Override("POST /api/importers/{extension}/file/restore", preview)
			server.Override("GET /api/tasks/t1", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
				testcheck.Check(t).Result(fmt.Fprintf(w, `{"task_id":"t1","name":"gramps_webapi.api.tasks.%s","state":"FAILURE","status":"lost","info":"worker stopped"}`, name))
			})
			file := filepath.Join(t.TempDir(), "input.gramps")
			testcheck.Require(t).Error(os.WriteFile(file, []byte("synthetic upload"), 0600))
			args = append(append(base, args...), file, "--target-tree", "fake-tree", "--dry-run")
			_, _, err := execute(t, "", args...)
			if err == nil || !strings.Contains(err.Error(), "job t1 was abandoned after it stopped responding: worker stopped") {
				t.Fatal("lost import preview was reported as a possible change", err)
			}
		})
	}
}
