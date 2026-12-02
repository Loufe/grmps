package job

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestJobWaitDeadlineCancelsInFlightRequest(t *testing.T) {
	canceled := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			canceled <- true
		case <-time.After(200 * time.Millisecond):
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"SUCCESS"}`))
			canceled <- false
		}
	}))
	defer srv.Close()
	client, _, _ := gramps.New(gramps.Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	_, err := (Runtime{Client: client}).Wait(context.Background(), "t1", 20*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "server-job get t1") {
		t.Fatalf("missing deadline and recovery instruction: %v", err)
	}
	if !<-canceled {
		t.Fatal("request continued after the wait deadline")
	}
}

func TestJobWaitDeadlineInterruptsPollingAndKeepsLastStatus(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"PROGRESS"}`))
	}))
	defer srv.Close()
	client, _, _ := gramps.New(gramps.Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	status, err := (Runtime{Client: client, PollInterval: time.Hour}).Wait(ctx, "t1", 20*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("polling ignored the wait deadline: elapsed=%s, err=%v", time.Since(start), err)
	}
	if status.State() != "PROGRESS" || !strings.Contains(string(status.JSON), "PROGRESS") || requests.Load() != 1 {
		t.Fatalf("lost the last status or fetched after the deadline: %v, %s, requests=%d", status.Record, status.JSON, requests.Load())
	}
}

func TestJobWaitHonorsParentCancellation(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()
	client, _, _ := gramps.New(gramps.Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-started
		cancel()
	}()
	_, err := (Runtime{Client: client}).Wait(ctx, "t1", time.Hour)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "server-job get t1") {
		t.Fatalf("lost parent cancellation or recovery instruction: %v", err)
	}
}

func TestJobWaitStopsOnObservationErrorBeforeProgressOrAnotherPoll(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"PROGRESS","info":{"current":9007199254740993}}`))
	}))
	defer srv.Close()
	client, _, _ := gramps.New(gramps.Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	wantErr := errors.New("receipt destination unavailable")
	ctx := observe.With(t.Context(), func(event observe.Event) {
		t.Error("progress reported after failed observation save", event)
	})
	runtime := Runtime{Client: client, PollInterval: time.Millisecond, OnStatus: func(status Status) error {
		if fmt.Sprint(status.Record["info"].(map[string]any)["current"]) != "9007199254740993" {
			t.Fatal("observation lost native precision", status)
		}
		return wantErr
	}}
	status, err := runtime.Wait(ctx, "t1", time.Second)
	if !errors.Is(err, wantErr) || status.State() != "PROGRESS" || requests.Load() != 1 {
		t.Fatal("failed observation continued polling or lost its status", status, err, requests.Load())
	}
}

func TestJobWaitObservesPendingProgressAndSuccess(t *testing.T) {
	states := []string{"PENDING", "PROGRESS", "SUCCESS"}
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(polls.Add(1)) - 1
		if index >= len(states) {
			t.Error("polled again after success")
		}
		state := states[min(index, len(states)-1)]
		if state == "SUCCESS" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"SUCCESS","result_object":{"file_name":"archive.zip"}}`))
		} else {
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"task_id":"t1","state":%q}`, state))
		}
	}))
	defer server.Close()
	client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic-token"}}})
	if err != nil {
		t.Fatal(err)
	}
	observed := []string{}
	runtime := Runtime{Client: client, PollInterval: time.Millisecond, OnStatus: func(status Status) error {
		observed = append(observed, string(status.State()))
		return nil
	}}
	status, err := runtime.Wait(t.Context(), "t1", time.Second)
	if err != nil || !slices.Equal(observed, states) || polls.Load() != 3 || status.State() != "SUCCESS" || status.Record["result_object"].(map[string]any)["file_name"] != "archive.zip" {
		t.Fatal("polling lost a transition, continued after completion or lost the result", observed, status, err)
	}
}

func TestAwaitLeavesResultPolicyToCallers(t *testing.T) {
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		polls.Add(1)
		state := strings.TrimPrefix(r.URL.Path, "/api/tasks/")
		testcheck.Check(t).Result(fmt.Fprintf(w, `{"task_id":%q,"state":%q,"result_object":null}`, state, state))
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic"}}})
	runtime := Runtime{Client: client, PollInterval: time.Millisecond}
	if state := (NativeResponse{JobID: "SUCCESS"}).State(); state != "PENDING" {
		t.Fatal("unobserved job state", state)
	}
	synchronous, err := runtime.Await(t.Context(), NativeResponse{Result: "text", Complete: true}, time.Second)
	if err != nil || synchronous.Result != "text" || synchronous.State() != "SUCCESS" || polls.Load() != 0 {
		t.Fatal("synchronous result changed or polled", synchronous, err, polls.Load())
	}
	done, err := runtime.Await(t.Context(), NativeResponse{JobID: "SUCCESS"}, time.Second)
	if err != nil || !done.Complete || done.Result != nil || done.State() != "SUCCESS" || done.JobStatus["state"] != "SUCCESS" {
		t.Fatal("null native result not left to the caller", done, err)
	}
	failed, err := runtime.Await(t.Context(), NativeResponse{JobID: "FAILURE"}, time.Second)
	if err == nil || failed.Complete || failed.JobID != "FAILURE" || failed.State() != "FAILURE" {
		t.Fatal("failed job lost its status", failed, err)
	}
}

func TestJobWaitRetriesTransientPollFailuresWithinOneBudget(t *testing.T) {
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch polls.Add(1) {
		case 1:
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"PROGRESS"}`))
		case 2:
			w.WriteHeader(http.StatusBadGateway)
		case 3:
			// A truncated body is a transport failure the client never replays.
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				testcheck.Check(t).Result(fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{"))
				testcheck.Check(t).Error(conn.Close())
			}
		default:
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"SUCCESS"}`))
		}
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	var retries atomic.Int32
	ctx := observe.With(t.Context(), func(event observe.Event) {
		if strings.Contains(event.Message, "status poll failed; retrying") {
			retries.Add(1)
		}
	})
	observed := []string{}
	runtime := Runtime{Client: client, PollInterval: time.Millisecond, OnStatus: func(status Status) error {
		observed = append(observed, string(status.State()))
		return nil
	}}
	status, err := runtime.Wait(ctx, "t1", 5*time.Second)
	if err != nil || status.State() != "SUCCESS" || polls.Load() != 4 || retries.Load() != 2 || !slices.Equal(observed, []string{"PROGRESS", "SUCCESS"}) {
		t.Fatal("transient poll failures stopped the wait", status, err, polls.Load(), retries.Load(), observed)
	}
}

func TestJobWaitStopsAtTheSharedBudgetOrPermanentFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		budget time.Duration
		polls  func(int32) bool
		want   string
	}{
		{name: "transient failures until the budget expires", status: http.StatusServiceUnavailable, budget: 100 * time.Millisecond, polls: func(n int32) bool { return n > 1 }, want: "the last status poll failed: GET /api/tasks/t1: HTTP 503"},
		{name: "permanent failure", status: http.StatusForbidden, budget: 5 * time.Second, polls: func(n int32) bool { return n == 2 }, want: "HTTP 403"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var polls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if polls.Add(1) == 1 {
					testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"PROGRESS"}`))
					return
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
			started := time.Now()
			status, err := (Runtime{Client: client, PollInterval: 10 * time.Millisecond}).Wait(t.Context(), "t1", tc.budget)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "server-job get t1") || status.State() != "PROGRESS" {
				t.Fatal("wait lost the failure, recovery instruction or last status", status, err)
			}
			if tc.status == http.StatusServiceUnavailable && (!errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 2*time.Second) {
				t.Fatal("retries exceeded the shared wait budget", err, time.Since(started))
			}
			if count := polls.Load(); !tc.polls(count) {
				t.Fatal("unexpected poll count", count)
			}
		})
	}
}

func TestJobWaitRetainsCancellationWhenAnErrorResponseArrives(t *testing.T) {
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if polls.Add(1) == 1 {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"PROGRESS"}`))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}, OnRequest: func(metric gramps.RequestMetric) {
		if metric.Status == http.StatusServiceUnavailable {
			cancel()
		}
	}})
	status, err := (Runtime{Client: client, PollInterval: time.Millisecond}).Wait(ctx, "t1", time.Second)
	var apiErr *gramps.APIError
	if !errors.Is(err, context.Canceled) || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatal("wait lost cancellation or the completed error response", err)
	}
	if status.State() != "PROGRESS" || polls.Load() != 2 || !strings.Contains(err.Error(), "server-job get t1") {
		t.Fatal("wait lost its last status or recovery instruction, or polled after cancellation", status, err, polls.Load())
	}
}

func TestStateTerminalCoversOnlyFinishedTasks(t *testing.T) {
	for state, want := range map[State]bool{Pending: false, "STARTED": false, "PROGRESS": false, "": false, Success: true, Failure: true, Revoked: true} {
		if state.Terminal() != want {
			t.Errorf("%q terminal = %t, want %t", state, !want, want)
		}
	}
}
