package write

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write/lock"
)

const (
	reviewedHash = "1111111111111111111111111111111111111111111111111111111111111111"
	changedHash  = "2222222222222222222222222222222222222222222222222222222222222222"
)

// reviewProbe is a synthetic reviewed workflow recording each preparation,
// whether the write lock was held while preparing, and each dispatch.
type reviewProbe struct {
	t        *testing.T
	lockPath string
	hash     string
	prepares int
	locked   []bool
	sent     []string
}

func newReviewProbe(t *testing.T) (*reviewProbe, Runtime) {
	t.Helper()
	writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("reviewed workflow sent %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	probe := &reviewProbe{t: t, lockPath: filepath.Join(t.TempDir(), "write.lock"), hash: reviewedHash}
	return probe, NewRuntime(writer, probe.lockPath)
}

func (probe *reviewProbe) flow() ReviewFlow[string, string] {
	return ReviewFlow[string, string]{
		Prepare: func(context.Context, *gramps.Client) (string, string, error) {
			probe.prepares++
			status, err := lock.Inspect(probe.lockPath)
			if err != nil {
				probe.t.Fatal(err)
			}
			probe.locked = append(probe.locked, status.Held)
			return "plan prepared with " + probe.hash, probe.hash, nil
		},
		Stale: "synthetic state changed since review; no write sent",
		Preview: func(plan, hash string) (string, error) {
			return "preview of " + plan + " as " + hash, nil
		},
		Send: func(_ context.Context, _ *Session, plan string) (string, error) {
			probe.sent = append(probe.sent, plan)
			return "sent " + plan, nil
		},
	}
}

func TestReviewedApplyPreparesOnceUnderTheLockAndSendsThatPlan(t *testing.T) {
	for _, review := range []Review{{Expect: reviewedHash, Required: true}, {}} {
		probe, runtime := newReviewProbe(t)
		result, err := probe.flow().Run(t.Context(), runtime, review)
		if err != nil || result != "sent plan prepared with "+reviewedHash {
			t.Fatal("reviewed apply failed", review, result, err)
		}
		if probe.prepares != 1 || len(probe.locked) != 1 || !probe.locked[0] {
			t.Fatal("apply did not prepare exactly once under the lock", review, probe.prepares, probe.locked)
		}
		if len(probe.sent) != 1 || probe.sent[0] != "plan prepared with "+reviewedHash {
			t.Fatal("apply did not send the plan it prepared under the lock", probe.sent)
		}
		if status, err := lock.Inspect(runtime.LockPath); err != nil || status.Held {
			t.Fatal("apply leaked the write lock", status, err)
		}
	}
}

func TestReviewedApplyRefusesAStaleReviewUnderTheLock(t *testing.T) {
	probe, runtime := newReviewProbe(t)
	probe.hash = changedHash
	_, err := probe.flow().Run(t.Context(), runtime, Review{Expect: reviewedHash, Required: true})
	var domain *fault.Error
	if !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode || !strings.Contains(err.Error(), "changed since review") {
		t.Fatal("stale review was not refused as stale", err)
	}
	if probe.prepares != 1 || !probe.locked[0] || len(probe.sent) != 0 {
		t.Fatal("stale review was not checked once under the lock without sending", probe.prepares, probe.locked, probe.sent)
	}
	if status, err := lock.Inspect(runtime.LockPath); err != nil || status.Held {
		t.Fatal("stale review leaked the write lock", status, err)
	}
}

func TestReviewedDryRunNeverTakesTheLock(t *testing.T) {
	probe, runtime := newReviewProbe(t)
	release, err := lock.Write(t.Context(), runtime.LockPath, lock.Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// A zero lock timeout fails at once if the dry run tries to take the lock.
	for _, review := range []Review{{DryRun: true, Required: true}, {DryRun: true, Expect: reviewedHash}} {
		preview, err := probe.flow().Run(t.Context(), runtime, review)
		if err != nil || preview != "preview of plan prepared with "+reviewedHash+" as "+reviewedHash {
			t.Fatal("dry run waited for the held write lock or lost its review hash", preview, err)
		}
	}
	probe.hash = changedHash
	if _, err := probe.flow().Run(t.Context(), runtime, Review{DryRun: true, Expect: reviewedHash}); err == nil {
		t.Fatal("dry run accepted a different --expect")
	}
	if probe.prepares != 3 || len(probe.sent) != 0 {
		t.Fatal("dry run sent its plan", probe.prepares, probe.sent)
	}
}

func TestReviewRequiredExpectFailsBeforeAnyRequest(t *testing.T) {
	for _, review := range []Review{{Required: true}, {Expect: "not-a-review-hash"}, {Expect: "not-a-review-hash", DryRun: true}} {
		probe, runtime := newReviewProbe(t)
		_, err := probe.flow().Run(t.Context(), runtime, review)
		var domain *fault.Error
		if !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode || !strings.Contains(err.Error(), "--expect") {
			t.Fatal("invalid review was not refused as input", review, err)
		}
		if probe.prepares != 0 || len(probe.sent) != 0 {
			t.Fatal("invalid review prepared or sent", review, probe.prepares, probe.sent)
		}
	}
}
