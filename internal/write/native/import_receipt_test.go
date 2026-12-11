package native

import (
	"context"
	"errors"
	"fmt"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

func savedJobReceipt(t *testing.T, client *gramps.Client) (ImportReceipt, string, string) {
	t.Helper()
	server := client.BaseURL()
	plan := ImportPlan{Input: ImportInput{Operation: "media_archive", TargetTree: "one"}, Identity: endpoint.Identity{Server: server}}
	hash, err := plan.ReviewHash()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "receipt.json")
	lockPath := filepath.Join(t.TempDir(), "write.lock")
	receipt, err := NewImportReceipt(path, plan, ReceiptRunning)
	if err != nil {
		t.Fatal(err)
	}
	receipt.JobID = "t1"
	if err := receipt.Save(); err != nil {
		t.Fatal(err)
	}
	if err := SaveFence(lockPath, Fence{Version: fenceVersion, Server: server, Tree: "one", Operation: "media_archive", ReviewHash: hash, JobID: "t1", Receipt: path, State: FenceRunning}); err != nil {
		t.Fatal(err)
	}
	return receipt, path, lockPath
}

func TestNativeReceiptPersistsTerminalResultsWithoutVerifyingData(t *testing.T) {
	for _, test := range []struct {
		state, result string
		receiptState  ReceiptState
		wantError     bool
	}{
		{"FAILURE", `{"exact":9007199254740993}`, ReceiptFailed, true},
		{"REVOKED", `"revoked by server"`, ReceiptRevoked, true},
		{"SUCCESS", `[9007199254740993]`, ReceiptCompletedUnverified, false},
		{"SUCCESS", `null`, ReceiptCompletedWithoutResult, true},
		{"SUCCESS", "", ReceiptCompletedWithoutResult, true},
	} {
		t.Run(test.state+"/"+test.result, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/api/tasks/t1" {
					t.Error("receipt observation replayed a mutation or read data", r.Method, r.URL)
				}
				result := ""
				if test.result != "" {
					result = `,"result_object":` + test.result
				}
				testcheck.Check(t).Result(fmt.Fprintf(w, `{"task_id":"t1","state":%q,"info":{"reason":"native detail","exact":9007199254740993}%s}`, test.state, result))
			}))
			defer server.Close()
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
			receipt, path, lockPath := savedJobReceipt(t, client)
			actual, err := observeNativeImport(t.Context(), client, receipt, time.Millisecond, time.Second)
			if (err != nil) != test.wantError || actual.State != test.receiptState || !actual.jobComplete() {
				t.Fatal("incorrect terminal receipt state", actual, err)
			}
			saved, readErr := ReadImportReceipt(t.Context(), path)
			if readErr != nil || saved.State != actual.State || saved.JobID != "t1" || saved.JobStatus.Str("state") != test.state || saved.JobStatus.Obj("info").Str("exact") != "9007199254740993" || saved.JobObserved.IsZero() || (saved.ObservationError != "") != test.wantError {
				t.Fatal("lost durable job result/error", saved, readErr)
			}
			result := nativeImportValue(saved, path)
			if result.Outcome.Verified || writetest.Document(t, result.Value)["data_verified"] != false || writetest.Document(t, result.Value)["job_complete"] != true {
				t.Fatal("terminal job claimed data verification", result)
			}
			if test.wantError && saved.NativeResult != nil {
				t.Fatal("failed/unusable result adopted as a usable import result", saved.NativeResult)
			}
			if _, err := os.Stat(lock.FencePath(lockPath)); err != nil {
				t.Fatal("job completion released the fence", err)
			}
		})
	}
}

func TestNativeReceiptSavesProgressBeforeCancellationOrNextPoll(t *testing.T) {
	for _, mode := range []string{"timeout", "cancel", "later_failure", "later_transport_error"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			var path string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/api/tasks/t1" {
					t.Error("unexpected observation request", r.Method, r.URL)
				}
				if calls.Add(1) > 1 {
					saved, err := ReadImportReceipt(t.Context(), path)
					if err != nil || saved.JobStatus.Str("state") != "PROGRESS" || saved.JobStatus.Obj("info").Str("current") != "9007199254740993" {
						t.Error("next poll started before progress was durable", saved, err)
					}
					if mode == "later_transport_error" {
						w.WriteHeader(503)
						return
					}
					testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"FAILURE","info":"native conflict","result_object":{"exact":9007199254740993}}`))
					return
				}
				testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"PROGRESS","info":{"current":9007199254740993}}`))
			}))
			defer server.Close()
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
			receipt, receiptPath, lockPath := savedJobReceipt(t, client)
			path = receiptPath
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx = observe.With(ctx, func(event observe.Event) {
				saved, err := ReadImportReceipt(t.Context(), path)
				if err != nil || saved.JobObserved.IsZero() {
					t.Fatal("progress reported before durable observation", saved, err)
				}
				if mode == "cancel" {
					cancel()
				}
			})
			interval, limit := time.Millisecond, 5*time.Second
			if mode == "timeout" || mode == "cancel" {
				interval = time.Hour
			}
			if mode == "timeout" {
				limit = time.Second
			}
			actual, err := observeNativeImport(ctx, client, receipt, interval, limit)
			if err == nil || actual.ObservationError == "" {
				t.Fatal("observation error lost", actual, err)
			}
			if mode == "timeout" && !errors.Is(err, context.DeadlineExceeded) || mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("context error not preserved", err)
			}
			saved, readErr := ReadImportReceipt(t.Context(), path)
			wantState := "PROGRESS"
			if mode == "later_failure" {
				wantState = "FAILURE"
			}
			if readErr != nil || saved.JobStatus.Str("state") != wantState || saved.ObservationError != actual.ObservationError || saved.JobObserved.IsZero() {
				t.Fatal("last valid observation lost after error", saved, actual, readErr)
			}
			if _, err := os.Stat(lock.FencePath(lockPath)); err != nil {
				t.Fatal("interrupted observation released fence", err)
			}
		})
	}
}

func startRestore(t *testing.T, runtime write.Runtime, file string) ImportOptions {
	t.Helper()
	options := nativeRuntimeOptions(file)
	preview, err := Import(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	options.DryRun, options.Expect, options.Receipt = false, writetest.Document(t, preview.Value).Str("review_hash"), filepath.Join(t.TempDir(), "receipt.json")
	if _, err := Import(t.Context(), runtime, options); err != nil {
		t.Fatal(err)
	}
	return options
}

func TestNativeFailedReceiptRecoveryRetainsFenceAndNeverRedispatches(t *testing.T) {
	for _, state := range []string{"FAILURE", "REVOKED"} {
		t.Run(state, func(t *testing.T) {
			runtime, fixture, file := nativeRuntimeServer(t)
			path := startRestore(t, runtime, file).Receipt
			fixture.Mu.Lock()
			fixture.State = state
			fixture.Mu.Unlock()
			options := job.NativeOptions{Wait: true, MaxWait: time.Second, PollInterval: time.Millisecond}
			for range 2 {
				_, err := RecoverImport(t.Context(), runtime, path, "", true, options)
				var failure *write.OutcomeError
				if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || failure.Result.Verified || writetest.Document(t, failure.Details).Obj("job_status").Str("state") != state {
					t.Fatal("terminal recovery lost structured status", err)
				}
				saved, err := ReadImportReceipt(t.Context(), path)
				if err != nil || saved.ObservationError == "" || !saved.jobComplete() || saved.State == ReceiptVerified {
					t.Fatal("terminal recovery was not durable", saved, err)
				}
				if session, err := runtime.Acquire(t.Context()); err == nil {
					session.Close()
					t.Fatal("failed native job allowed later mutations")
				}
			}
			fixture.Mu.Lock()
			defer fixture.Mu.Unlock()
			if fixture.Dispatches != 1 {
				t.Fatal("failed recovery replayed mutation", fixture.Dispatches)
			}
		})
	}
}

func TestNativeReceiptReverificationInvalidatesPreviousDataSuccess(t *testing.T) {
	runtime, fixture, file := nativeRuntimeServer(t)
	path := startRestore(t, runtime, file).Receipt
	fixture.Mu.Lock()
	fixture.State = "SUCCESS"
	fixture.Mu.Unlock()
	options := job.NativeOptions{Wait: true, MaxWait: time.Second, PollInterval: time.Millisecond}
	if result, err := RecoverImport(t.Context(), runtime, path, "", false, options); err != nil || !result.Outcome.Verified {
		t.Fatal("initial verification failed", result, err)
	}
	fixture.Mu.Lock()
	fixture.Restored = false
	fixture.Mu.Unlock()
	for range 2 {
		result, err := RecoverImport(t.Context(), runtime, path, "", false, options)
		var failure *write.OutcomeError
		if !errors.As(err, &failure) || failure.Result.Verified || writetest.Document(t, result.Value)["data_verified"] != false || writetest.Document(t, failure.Details)["data_verified"] != false || failure.Result.DiffComplete == nil || *failure.Result.DiffComplete || len(result.Diff) != 0 {
			t.Fatal("failed re-verification claimed current data success", result, err)
		}
		saved, readErr := ReadImportReceipt(t.Context(), path)
		if readErr != nil || saved.State != ReceiptCompletedUnverified || saved.Verification != nil || !saved.jobComplete() {
			t.Fatal("failed re-verification retained stale success", saved, readErr)
		}
	}
	fixture.Mu.Lock()
	defer fixture.Mu.Unlock()
	if fixture.Dispatches != 1 {
		t.Fatal("re-verification replayed the restore", fixture.Dispatches)
	}
}

func TestNativeImportReceiptPreservesExactNumbersAndDetectsChanges(t *testing.T) {
	var evidence resource.Object
	if err := jsoninput.Decode([]byte(`{"handle":"one","future":{"exact":9007199254740993}}`), &evidence); err != nil {
		t.Fatal(err)
	}
	plan := ImportPlan{Input: ImportInput{Operation: "media_archive", TargetTree: "one"}, MediaBefore: []resource.Object{evidence}}
	path := filepath.Join(t.TempDir(), "receipt.json")
	receipt, err := NewImportReceipt(path, plan, ReceiptUncertain)
	if err != nil {
		t.Fatal(err)
	}
	if err := receipt.Save(); err != nil {
		t.Fatal(err)
	}
	read, err := ReadImportReceipt(t.Context(), path)
	if err != nil || read.Plan.MediaBefore[0].Obj("future").Str("exact") != "9007199254740993" {
		t.Fatal("receipt lost exact native evidence", read, err)
	}
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		strings.Replace(string(valid), `"handle":"one"`, `"handle":"changed"`, 1),
		strings.Replace(string(valid), `{`, `{"kind":"ignored",`, 1),
		strings.Replace(string(valid), `"intent":{`, `"intent":{"media_before":[],`, 1),
	} {
		if !strings.Contains(string(valid), `"intent":{`) || body == string(valid) {
			t.Fatal("receipt fixture changed shape", string(valid))
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadImportReceipt(t.Context(), path); err == nil {
			t.Fatal("modified receipt or duplicate JSON field accepted", body)
		}
	}
}

func TestOversizedReceiptPreservesReadableCheckpoint(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "receipt.json")
	receipt, err := NewImportReceipt(path, ImportPlan{Input: ImportInput{Operation: "media_archive", TargetTree: "one"}}, ReceiptRunning)
	if err != nil {
		t.Fatal(err)
	}
	receipt.JobID = "test-job"
	encoded, err := resource.Encode(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := atomicfile.Create(path, receipt.encode(len(encoded)-1)); !errors.Is(err, fileinput.ErrTooLarge) {
		t.Fatalf("oversized initial receipt: %v", err)
	}
	if err := atomicfile.Create(path, receipt.encode(len(encoded))); err != nil {
		t.Fatal(err)
	}
	receipt.JobStatus = resource.Object{"info": "more detail from server"}
	if err := atomicfile.Replace(path, receipt.encode(len(encoded))); !errors.Is(err, fileinput.ErrTooLarge) {
		t.Fatalf("oversized job observation: %v", err)
	}
	last, err := ReadImportReceipt(t.Context(), path)
	if err != nil || last.JobID != receipt.JobID || last.State != ReceiptRunning || last.JobStatus != nil {
		t.Fatal("lost last readable checkpoint", last, err)
	}
}

func TestReadImportReceiptValidatesItsInput(t *testing.T) {
	for _, input := range []ImportInput{{Operation: "media_archive"}, {Operation: "media_archive", TargetTree: "-"}, {Operation: "restore", Extension: "ged", TargetTree: "one"}} {
		path := filepath.Join(t.TempDir(), "receipt.json")
		receipt, err := NewImportReceipt(path, ImportPlan{Input: input}, ReceiptUncertain)
		if err != nil {
			t.Fatal(err)
		}
		if err := receipt.Save(); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadImportReceipt(t.Context(), path); err == nil {
			t.Fatal("receipt with invalid input accepted", input)
		}
	}
}

func TestReceiptStatePredicates(t *testing.T) {
	for _, tc := range []struct {
		state                     ReceiptState
		completed, neverCommitted bool
	}{
		{ReceiptNotDispatched, false, true}, {ReceiptDispatching, false, false}, {ReceiptRejected, false, true}, {ReceiptUncertain, false, false},
		{ReceiptRunning, false, false}, {ReceiptFailed, false, false}, {ReceiptRevoked, false, false}, {ReceiptCompletedWithoutResult, false, false},
		{ReceiptCompletedUnverified, true, false}, {ReceiptVerified, true, false},
	} {
		if tc.state.Completed() != tc.completed || tc.state.NeverCommitted() != tc.neverCommitted {
			t.Errorf("%s: completed %t, never committed %t", tc.state, tc.state.Completed(), tc.state.NeverCommitted())
		}
	}
}
