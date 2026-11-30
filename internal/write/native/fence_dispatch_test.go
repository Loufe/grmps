package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

// fenceSession acquires a session on a private lock and returns its path.
// The server refuses every request with 422.
func fenceSession(t *testing.T) (*write.Session, string) {
	t.Helper()
	lockPath := filepath.Join(t.TempDir(), "write.lock")
	writer := writetest.Writer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnprocessableEntity) })
	session, err := write.NewRuntime(writer, lockPath).Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	return session, lockPath
}

// errRefused asks the fenced send to send its request, which the server refuses.
var errRefused = errors.New("send to the refusing server")

func TestDispatchFencedRefusesOverwriteAndReleasesOnlyRejections(t *testing.T) {
	session, lockPath := fenceSession(t)
	fence := Fence{Version: fenceVersion, Server: "test", Tree: "one", Operation: "repair", ReviewHash: "review", State: FenceDispatching}
	sends := 0
	send := func(err error) func(write.Change) error {
		return func(change write.Change) error {
			sends++
			if _, statErr := os.Stat(lock.FencePath(lockPath)); statErr != nil {
				t.Error("request sent before its fence was published", statErr)
			}
			if errors.Is(err, errRefused) {
				_, err = session.Send(t.Context(), change, gramps.Request{Method: http.MethodPost, Path: "trees/one/repair"})
			}
			return err
		}
	}
	for _, test := range []struct {
		name string
		err  error
		held bool
	}{
		{"success", nil, true},
		{"rejected request", errRefused, false},
		{"rejected before request", write.Rejected(errors.New("receipt not saved")), false},
		{"lost response", context.DeadlineExceeded, true},
	} {
		held, err := dispatchFenced(session, fence, write.TreeMaintenance, send(test.err))
		_, statErr := os.Stat(lock.FencePath(lockPath))
		var apiErr *gramps.APIError
		failed := errors.Is(err, test.err) || errors.Is(test.err, errRefused) && errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity
		if held != test.held || !failed || (statErr == nil) != test.held {
			t.Fatal(test.name, "fence state", held, err, statErr)
		}
		if !held {
			continue
		}
		before := sends
		if held, err := dispatchFenced(session, Fence{Version: fenceVersion, Operation: "migrate"}, write.TreeMaintenance, send(nil)); held || err == nil || sends != before {
			t.Fatal(test.name, "existing fence was overwritten or a second request was sent", held, err)
		}
		stored, err := ReadFence(t.Context(), lockPath)
		if err != nil || stored.Operation != "repair" {
			t.Fatal(test.name, "existing fence changed", stored, err)
		}
		if err := os.Remove(lock.FencePath(lockPath)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFenceFilesKeepTheirMarshalledBytesAndRecoveryHash(t *testing.T) {
	session, lockPath := fenceSession(t)
	fence := Fence{Version: fenceVersion, Server: "https://gramps.example", Tree: "one", Operation: "import <&>", ReviewHash: "review", State: FenceDispatching}
	want, err := json.Marshal(fence)
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	check := func(stage string) {
		t.Helper()
		data, err := os.ReadFile(lock.FencePath(lockPath))
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("%s fence bytes %q, want %q: %v", stage, data, want, err)
		}
		stored, err := ReadFence(t.Context(), lockPath)
		if err != nil {
			t.Fatal(err)
		}
		storedHash, storedErr := stored.Hash()
		hash, err := fence.Hash()
		if err != nil || storedErr != nil || storedHash != hash {
			t.Fatal(stage, "recovery hash changed", storedHash, hash, err, storedErr)
		}
	}
	if held, err := dispatchFenced(session, fence, write.TreeMaintenance, func(write.Change) error { return nil }); !held || err != nil {
		t.Fatal(held, err)
	}
	check("dispatched")
	if err := SaveFence(lockPath, fence); err != nil {
		t.Fatal(err)
	}
	check("saved")
}
