package native

import (
	"context"
	"errors"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/testutil/nativeimportfixture"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

func nativeRuntimeServer(t *testing.T) (write.Runtime, *nativeimportfixture.Fixture, string) {
	t.Helper()
	runtime, fixture, file, _ := observedRuntimeServer(t)
	return runtime, fixture, file
}

// observedRuntimeServer also returns the request observer the runtime's
// client calls when it is set.
func observedRuntimeServer(t *testing.T) (write.Runtime, *nativeimportfixture.Fixture, string, *func(gramps.RequestMetric)) {
	t.Helper()
	fixture := nativeimportfixture.New(t)
	observe := new(func(gramps.RequestMetric))
	_, writer, err := gramps.New(gramps.Config{URL: fixture.URL, Timeout: 30 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: fixture.Token}}, OnRequest: func(metric gramps.RequestMetric) {
		if *observe != nil {
			(*observe)(metric)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	return write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock")), fixture, fixture.File, observe
}

func nativeRuntimeOptions(file string) ImportOptions {
	return ImportOptions{
		Input:  ImportInput{Operation: "restore", File: file, Extension: "gramps", TargetTree: "one"},
		DryRun: true,
		Job:    job.NativeOptions{Wait: false, MaxWait: 5 * time.Second, PollInterval: time.Millisecond},
	}
}

func TestNativeRuntimeFencesPendingWritesAndRecoversWithoutRedispatch(t *testing.T) {
	runtime, fixture, file, observe := observedRuntimeServer(t)
	options := nativeRuntimeOptions(file)
	preview, err := Import(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	options.DryRun, options.Expect, options.Receipt = false, writetest.Document(t, preview.Value).Str("review_hash"), filepath.Join(t.TempDir(), "receipt.json")
	result, err := Import(t.Context(), runtime, options)
	if err != nil || result.Outcome.Outcome != "started" || result.Outcome.Verified {
		t.Fatal(result, err)
	}
	receipt, err := ReadImportReceipt(t.Context(), options.Receipt)
	if err != nil || receipt.JobID != "job-one" || receipt.State != ReceiptRunning {
		t.Fatal(receipt, err)
	}
	if session, err := runtime.Acquire(t.Context()); err == nil {
		session.Close()
		t.Fatal("pending native job permitted another writer")
	}
	wait := options.Job
	// Interrupt after a successful pending observation, without waiting for a timer.
	pending, cancel := context.WithCancel(t.Context())
	defer cancel()
	*observe = func(metric gramps.RequestMetric) {
		if metric.Path == "/api/tasks/job-one" {
			cancel()
		}
	}
	wait.Wait = true
	if _, err := RecoverImport(pending, runtime, options.Receipt, "", true, wait); !errors.Is(err, context.Canceled) {
		t.Fatal("active known job was overridden or lost cancellation", err)
	}
	*observe = nil
	receipt, err = ReadImportReceipt(t.Context(), options.Receipt)
	if err != nil || receipt.JobStatus.Str("state") != "PENDING" || receipt.ObservationError == "" || receipt.jobComplete() {
		t.Fatal("interruption lost its last native observation", receipt, err)
	}
	fixture.Mu.Lock()
	fixture.State = "SUCCESS"
	fixture.Mu.Unlock()
	wait.MaxWait = 5 * time.Second
	result, err = RecoverImport(t.Context(), runtime, options.Receipt, "", false, wait)
	if err != nil || !result.Outcome.Verified || writetest.Document(t, result.Value).Obj("verification")["records_match_backup"] != true {
		t.Fatal(result, err)
	}
	if _, err := os.Stat(lock.FencePath(runtime.LockPath)); !os.IsNotExist(err) {
		t.Fatal("verified operation retained its fence", err)
	}
	receipt, err = ReadImportReceipt(t.Context(), options.Receipt)
	if err != nil || receipt.JobStatus.Str("state") != "SUCCESS" || receipt.ObservationError != "" || receipt.State != "verified" || !receipt.jobComplete() {
		t.Fatal("successful recovery did not replace stale observation error", receipt, err)
	}
	fixture.Mu.Lock()
	defer fixture.Mu.Unlock()
	if fixture.Dispatches != 1 {
		t.Fatal("recovery dispatched again", fixture.Dispatches)
	}
}

func TestNativeRuntimeSeparatesStaleRejectedUncertainAndUnchangedImports(t *testing.T) {
	for _, mode := range []string{"stale", "rejected", "uncertain", "unchanged"} {
		t.Run(mode, func(t *testing.T) {
			runtime, fixture, file := nativeRuntimeServer(t)
			options := nativeRuntimeOptions(file)
			if mode == "unchanged" {
				fixture.Mu.Lock()
				fixture.Restored = true
				fixture.Mu.Unlock()
			}
			preview, err := Import(t.Context(), runtime, options)
			if err != nil {
				t.Fatal(err)
			}
			fixture.Mu.Lock()
			switch mode {
			case "stale":
				fixture.Changed = true
			case "rejected":
				fixture.Reject = 403
			case "uncertain":
				fixture.Reject = 500
			}
			fixture.Mu.Unlock()
			options.DryRun, options.Expect, options.Receipt = false, writetest.Document(t, preview.Value).Str("review_hash"), filepath.Join(t.TempDir(), "receipt.json")
			result, err := Import(t.Context(), runtime, options)
			_, fenceErr := os.Stat(lock.FencePath(runtime.LockPath))
			switch mode {
			case "unchanged":
				if err != nil || result.Outcome.Outcome != "unchanged" || !result.Outcome.Verified {
					t.Fatal(result, err)
				}
				if _, err := os.Stat(options.Receipt); !os.IsNotExist(err) {
					t.Fatal("no-op created a dispatch receipt", err)
				}
			case "stale":
				if err == nil {
					t.Fatal("stale review was accepted")
				}
				if _, err := os.Stat(options.Receipt); !os.IsNotExist(err) {
					t.Fatal("stale review created a receipt", err)
				}
			default:
				var failure *write.OutcomeError
				if !errors.As(err, &failure) {
					t.Fatal("dispatch lost its outcome receipt", err)
				}
				receipt, readErr := ReadImportReceipt(t.Context(), options.Receipt)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if mode == "rejected" && (failure.Result.Outcome != "unchanged" || receipt.State != ReceiptRejected) {
					t.Fatal(result, receipt, err)
				}
				if mode == "uncertain" && (failure.Result.Outcome != "uncertain" || receipt.State != "uncertain" || fenceErr != nil) {
					t.Fatal(result, receipt, fenceErr, err)
				}
			}
			if mode != "uncertain" && !os.IsNotExist(fenceErr) {
				t.Fatal("non-dispatched or rejected import retained a fence", fenceErr)
			}
			if mode == "uncertain" {
				assertUnknownImportRecovery(t, runtime, fixture, options)
			}
			fixture.Mu.Lock()
			defer fixture.Mu.Unlock()
			expected := 1
			if mode == "stale" || mode == "unchanged" {
				expected = 0
			}
			if fixture.Dispatches != expected {
				t.Fatal("unexpected dispatch count", fixture.Dispatches, expected)
			}
		})
	}
}

// A fence published after the lock was taken, which a command cannot arrange,
// stops the import before its receipt exists: nothing was sent and nothing
// needs recovery.
func TestNativeImportStoppedBeforeItsReceiptReportsNothingSent(t *testing.T) {
	runtime, fixture, file, observe := observedRuntimeServer(t)
	options := nativeRuntimeOptions(file)
	preview, err := Import(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	options.DryRun, options.Expect, options.Receipt = false, writetest.Document(t, preview.Value).Str("review_hash"), filepath.Join(t.TempDir(), "receipt.json")
	*observe = func(gramps.RequestMetric) {
		if err := os.WriteFile(lock.FencePath(runtime.LockPath), []byte("{}"), 0600); err != nil {
			t.Error(err)
		}
	}
	result, err := Import(t.Context(), runtime, options)
	var failure *write.OutcomeError
	var domain *fault.Error
	if !errors.As(err, &failure) || failure.Result.Outcome != planmodel.Unchanged || len(failure.Result.Recovery) != 0 || failure.Details != nil || result.Outcome.Outcome != planmodel.Unchanged || !errors.As(err, &domain) || domain.Code != fault.PendingMutationCode {
		t.Fatal("import stopped before its receipt was not reported as not sent", result, err)
	}
	if _, err := os.Stat(options.Receipt); !os.IsNotExist(err) {
		t.Fatal("import stopped before dispatch created a receipt", err)
	}
	fixture.Mu.Lock()
	defer fixture.Mu.Unlock()
	if fixture.Dispatches != 0 {
		t.Fatal("import dispatched past a pending fence", fixture.Dispatches)
	}
}

// Request metrics expose phase deadlines without delaying dispatch, observation or readback.
func TestNativePhasesReceiveIndependentBudgets(t *testing.T) {
	for _, operation := range []string{"restore", "recovery"} {
		t.Run(operation, func(t *testing.T) {
			runtime, fixture, file, observe := observedRuntimeServer(t)
			fixture.Mu.Lock()
			fixture.State = "SUCCESS"
			fixture.Mu.Unlock()
			options := nativeRuntimeOptions(file)
			// Give readback room on loaded runners and keep the phase deadline
			// earlier than the HTTP client's request deadline in the metrics.
			options.Job.MaxWait = 15 * time.Second
			preview, err := Import(t.Context(), runtime, options)
			if err != nil {
				t.Fatal(err)
			}
			var dispatch, observation, verification time.Time
			*observe = func(metric gramps.RequestMetric) {
				switch {
				case dispatch.IsZero() && metric.Method == "POST":
					dispatch = metric.Deadline
				case strings.HasPrefix(metric.Path, "/api/tasks/"):
					observation = metric.Deadline
				case !observation.IsZero() && verification.IsZero():
					verification = metric.Deadline
				default:
					return
				}
				if metric.Deadline.IsZero() || metric.Deadline.After(metric.Started.Add(options.Job.MaxWait)) {
					t.Error("native phase exceeded its budget", metric.Path, metric.Deadline)
				}
			}
			options.DryRun, options.Expect = false, writetest.Document(t, preview.Value).Str("review_hash")
			options.Receipt = filepath.Join(t.TempDir(), "receipt.json")
			options.Job.Wait = operation == "restore"
			result, err := Import(t.Context(), runtime, options)
			if err == nil && operation == "recovery" {
				options.Job.Wait = true
				result, err = RecoverImport(t.Context(), runtime, options.Receipt, "", false, options.Job)
			}
			if err != nil || !result.Outcome.Verified {
				t.Fatal(result, err)
			}
			if dispatch.IsZero() || !observation.After(dispatch) || !verification.After(observation) {
				t.Fatal("native phases shared a deadline", dispatch, observation, verification)
			}
			fixture.Mu.Lock()
			defer fixture.Mu.Unlock()
			if fixture.Dispatches != 1 {
				t.Fatal("native completion redispatched", fixture.Dispatches)
			}
		})
	}
}

func assertUnknownImportRecovery(t *testing.T, runtime write.Runtime, fixture *nativeimportfixture.Fixture, options ImportOptions) {
	t.Helper()
	if _, err := RecoverImport(t.Context(), runtime, options.Receipt, "", false, options.Job); err == nil {
		t.Fatal("unknown job recovered without explicit inspection")
	}
	fixture.Mu.Lock()
	fixture.Restored = true
	fixture.Mu.Unlock()
	result, err := RecoverImport(t.Context(), runtime, options.Receipt, "", true, options.Job)
	if err != nil || !result.Outcome.Verified {
		t.Fatal("inspected unknown dispatch did not verify data", result, err)
	}
	if _, err := os.Stat(lock.FencePath(runtime.LockPath)); !os.IsNotExist(err) {
		t.Fatal("verified unknown dispatch retained a fence", err)
	}
}
