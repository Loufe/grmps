package cli

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/clibinary"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/lock"
	"github.com/Loufe/grmps/internal/write/native"
)

func maintenanceServer(t *testing.T) ([]string, *string, *int, *int, *string) {
	t.Helper()
	cleanEnvironment(t)
	state := "PENDING"
	response := `{"task":{"id":"job-one"}}`
	dispatches, reject := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","role":4,"tree":"one"}`))
		case "/api/trees/-", "/api/trees/one":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"id":"one","name":"Synthetic","enabled":true}`))
		case "/api/trees/one/repair", "/api/trees/one/migrate":
			dispatches++
			switch reject {
			case 0:
				testcheck.Check(t).Result(fmt.Fprint(w, response))
			case http.StatusConflict:
				w.WriteHeader(reject)
				testcheck.Check(t).Result(fmt.Fprint(w, `{"error":{"code":409,"message":"Another task is already running on this tree","type":"task_locked","task":{"href":"/api/tasks/job-holder","id":"job-holder"}}}`))
			default:
				w.WriteHeader(reject)
				testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"rejected"}`))
			}
		case "/api/tasks/job-one":
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"task_id":"job-one","state":%q,"result_object":{"native":true}}`, state))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":["RepairTree","UpgradeSchema"]}`))
	token := "header." + claims + ".signature"
	path := filepath.Join(t.TempDir(), "session.json")
	if err := config.Save(path, config.Config{URL: server.URL, Username: "Alice", Tokens: gramps.Tokens{Access: token}}); err != nil {
		t.Fatal(err)
	}
	return []string{"--url", server.URL, "--config", path}, &state, &dispatches, &reject, &response
}

func TestQueuedMaintenanceFencesLaterWritersAndRequiresReviewedTerminalRelease(t *testing.T) {
	t.Parallel()
	base, state, dispatches, _, _ := maintenanceServer(t)
	out, _, err := execute(t, "", append(base, confirmedArgs(t, base, "tree", "repair", "--wait=false")...)...)
	if err != nil {
		t.Fatal(err)
	}
	var result resource.Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &result))
	if result.Str("outcome") != "started" || result.Obj("result").Str("job_id") != "job-one" {
		t.Fatal("queued job lost", result)
	}
	lockPath := testSharedWriteLockPath(t)
	if release, err := lock.Write(t.Context(), lockPath, lock.Owner{}, time.Second, nil); err == nil {
		release()
		t.Fatal("pending remote writes escaped fencing")
	}
	_, _, err = execute(t, "", append(base, confirmedArgs(t, base, "tree", "repair", "--wait=false")...)...)
	if err == nil || *dispatches != 1 {
		t.Fatal("pending repair resubmitted", err)
	}
	out, _, err = execute(t, "", append(base, "tree", "pending", "status")...)
	if err != nil {
		t.Fatal(err)
	}
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &result))
	_, _, err = execute(t, "", append(base, "tree", "pending", "release", "--expect", result.Str("recovery_hash"))...)
	if err == nil {
		t.Fatal("active job was released")
	}
	*state = "SUCCESS"
	out, _, err = execute(t, "", append(base, "tree", "pending", "status")...)
	if err != nil {
		t.Fatal(err)
	}
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &result))
	if result["can_release"] != true {
		t.Fatal("terminal native job not confirmed", result)
	}
	_, _, err = execute(t, "", append(base, "tree", "pending", "release", "--expect", result.Str("recovery_hash"))...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lock.FencePath(lockPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("released fence persisted", err)
	}
}

func TestMaintenanceFenceSurvivesRealCLIExitAndRestart(t *testing.T) {
	t.Parallel()
	base, state, dispatches, _, _ := maintenanceServer(t)
	binary := clibinary.Path(t)
	run := func(args []string) ([]byte, error) {
		command := exec.CommandContext(t.Context(), binary, args...)
		command.Env = processEnv(t)
		return command.CombinedOutput()
	}
	args := append(slices.Clone(base), append([]string{"--lock-timeout", "0"}, confirmedArgs(t, base, "tree", "repair", "--wait=false")...)...)
	if output, err := run(args); err != nil || !strings.Contains(string(output), `"outcome":"started"`) {
		t.Fatalf("first CLI dispatch: %v\n%s", err, output)
	}
	if _, err := run(args); err == nil || *dispatches != 1 {
		t.Fatal("new CLI process redispatched pending maintenance", err, *dispatches)
	}
	lockPath := testSharedWriteLockPath(t)
	fence, err := native.ReadFence(t.Context(), lockPath)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := fence.Hash()
	*state = "FAILURE"
	if output, err := run(append(slices.Clone(base), "tree", "pending", "release", "--expect", hash)); err != nil || *dispatches != 1 || !strings.Contains(string(output), `"released":true`) {
		t.Fatalf("new CLI recovery replayed or lost job: %v\n%s", err, output)
	}
}

func TestMaintenanceRejectionRemovesFenceButUncertainDispatchPreservesIt(t *testing.T) {
	t.Parallel()
	// 409 is a job holding the tree's lock, which the refusal names.
	for _, code := range []int{403, 409, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			base, _, _, reject, _ := maintenanceServer(t)
			*reject = code
			out, _, err := execute(t, "", append(base, confirmedArgs(t, base, "tree", "repair", "--wait=false")...)...)
			if err == nil || code == 409 && !strings.Contains(err.Error(), "(job job-holder is running on this tree)") {
				t.Fatal("rejection succeeded or lost the lock holder", err)
			}
			var receipt resource.Object
			testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &receipt))
			path := testSharedWriteLockPath(t)
			_, statErr := os.Stat(lock.FencePath(path))
			if code != 500 {
				if receipt.Str("outcome") != "unchanged" || !errors.Is(statErr, os.ErrNotExist) {
					t.Fatal("rejection retained fence", receipt, statErr)
				}
			} else {
				if receipt.Str("outcome") != "uncertain" || statErr != nil {
					t.Fatal("uncertain dispatch lost fence", receipt, statErr)
				}
			}
		})
	}
}

func TestSynchronousMigrationAcceptsNativeNullAndConfirmsCompletion(t *testing.T) {
	t.Parallel()
	base, _, dispatches, _, response := maintenanceServer(t)
	*response = "null"
	out, _, err := execute(t, "", append(base, confirmedArgs(t, base, "tree", "migrate")...)...)
	var result resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.Obj("result")["complete"] != true || result.Obj("result")["completion_verified"] != true || result["verified"] != false || *dispatches != 1 {
		t.Fatal("synchronous native migration result rejected or certainty changed", out, err, *dispatches)
	}
	lockPath := testSharedWriteLockPath(t)
	if _, err := os.Stat(lock.FencePath(lockPath)); !os.IsNotExist(err) {
		t.Fatal("confirmed migration retained its fence", err)
	}
}
