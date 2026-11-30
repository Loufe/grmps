package native

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Loufe/grmps/internal/gramps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestEveryFenceKindChecksTreeBeforeJobOrRelease(t *testing.T) {
	for _, operation := range []string{"repair", "migrate", "restore", "media_archive", "sync"} {
		t.Run(operation, func(t *testing.T) {
			writer := writetest.WriterWith(t, gramps.Tokens{Access: writetest.ScopedToken("one")}, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/users/-/" {
					t.Error("foreign tree fence inspected a job", r.URL.Path)
				}
				testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Test","tree":"one"}`))
			})
			client := writer.Client()
			runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
			fence := Fence{Version: fenceVersion, Server: client.BaseURL(), Tree: "other", Operation: operation, ReviewHash: "review", JobID: "job-one"}
			if err := SaveFence(runtime.LockPath, fence); err != nil {
				t.Fatal(err)
			}
			hash, err := fence.Hash()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := PendingMutation(t.Context(), runtime, "release", hash, true); err == nil || !strings.Contains(err.Error(), "another tree") {
				t.Fatal("foreign tree released", err)
			}
			if _, err := ReadFence(t.Context(), runtime.LockPath); err != nil {
				t.Fatal("foreign fence removed", err)
			}
		})
	}
}

func TestFenceRecoveryCannotStartAnotherMutation(t *testing.T) {
	fake := grampsfake.New(t)
	runtime := write.NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	fence := Fence{Version: fenceVersion, Server: "synthetic", Tree: "one", Operation: "restore", ReviewHash: "review", Started: time.Now()}
	if err := SaveFence(runtime.LockPath, fence); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Acquire(context.Background()); err == nil {
		t.Fatal("writer ignored fence")
	}
	session, err := runtime.Recover(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if _, err := session.Execute(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "recovery") {
		t.Fatal("recovery permitted execution", err)
	}
}

func TestNativeFenceAlsoBlocksCurrentSessionFromDispatchingAgain(t *testing.T) {
	fake := grampsfake.New(t)
	runtime := write.NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	session, err := runtime.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := SaveFence(runtime.LockPath, Fence{Version: fenceVersion, Server: "test", Tree: "one", Operation: "restore", ReviewHash: "review"}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Execute(t.Context(), nil); err == nil {
		t.Fatal("session dispatched while native fence exists")
	}
}

// Fences are saved recovery state: a fence saved with a zero start still reads
// back with the same recovery hash, and its states keep their serialized
// values.
func TestSavedFenceFormIsStable(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "write.lock")
	saved := `{"version":1,"server":"https://gramps.example.invalid/api/","tree":"one","actor":"Test","operation":"repair","review_hash":"review","job_id":"job-one","state":"pending","started":"0001-01-01T00:00:00Z"}`
	if err := os.WriteFile(lock.FencePath(lockPath), []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	fence, err := ReadFence(t.Context(), lockPath)
	if err != nil || fence.State != FencePending || !fence.Started.IsZero() {
		t.Fatal("saved fence with a zero start was not read", fence, err)
	}
	if encoded, err := json.Marshal(fence); err != nil || string(encoded) != saved {
		t.Fatal("fence encoding changed", string(encoded), err)
	}
	if hash, err := fence.Hash(); err != nil || hash != "73a3bd441b57f96819a207db6a7a28f887b7ed881423cb09cd36a725bcef76b3" {
		t.Fatal("fence recovery hash changed", hash, err)
	}
	identity := endpoint.Identity{Server: "https://gramps.example.invalid/api/", User: resource.Object{"name": "Test"}}
	fresh := newFence(identity, "one", "migrate", "review")
	if fresh.Version != fenceVersion || fresh.State != FenceDispatching || fresh.Actor != "Test" || fresh.Tree != "one" || fresh.Started.IsZero() || fresh.Started.Location() != time.UTC {
		t.Fatal("new fence is incomplete", fresh)
	}
	for state, want := range map[FenceState]string{FenceDispatching: "dispatching", FencePending: "pending", FenceRunning: "running", FenceCompletedUnverified: "completed_unverified"} {
		if encoded, err := json.Marshal(state); err != nil || string(encoded) != `"`+want+`"` {
			t.Fatal("fence state encoding changed", state, string(encoded), err)
		}
	}
}
