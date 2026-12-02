package job

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNativeOperationFailuresRetainRecovery(t *testing.T) {
	for _, tc := range []struct {
		name           string
		dispatchStatus int
		reply          string
		pollStatus     int
		state          string
		cancel         bool
		wantJobID      string
		wantState      State
	}{
		{name: "failed job", state: "FAILURE", wantJobID: "job-1", wantState: "FAILURE"},
		{name: "revoked job", state: "REVOKED", wantJobID: "job-1", wantState: "REVOKED"},
		{name: "interrupted wait", state: "PROGRESS", cancel: true, wantJobID: "job-1", wantState: "PROGRESS"},
		{name: "poll rejected", pollStatus: http.StatusForbidden, wantJobID: "job-1", wantState: "PENDING"},
		{name: "malformed dispatch response", reply: "{"},
		{name: "dispatch rejected", dispatchStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts, gets atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /api/operation":
					posts.Add(1)
					if tc.dispatchStatus != 0 {
						w.WriteHeader(tc.dispatchStatus)
						return
					}
					reply := tc.reply
					if reply == "" {
						reply = `{"task":{"id":"job-1"}}`
					}
					testcheck.Check(t).Result(fmt.Fprint(w, reply))
				case "GET /api/tasks/job-1":
					gets.Add(1)
					if tc.pollStatus != 0 {
						w.WriteHeader(tc.pollStatus)
						return
					}
					testcheck.Check(t).Result(fmt.Fprintf(w, `{"task_id":"job-1","state":%q}`, tc.state))
				default:
					t.Error("unexpected request", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client, writer, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic"}}, OnRequest: func(metric gramps.RequestMetric) {
				if tc.cancel && metric.Method == "GET" {
					cancel()
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := NativeOperation(ctx, client, writer.Do, "operation", nil, NativeOptions{Wait: true, MaxWait: 5 * time.Second, PollInterval: time.Hour}, false)
			if err == nil || tc.cancel && !errors.Is(err, context.Canceled) || posts.Load() != 1 {
				t.Fatal("lost operation failure or repeated dispatch", result, err, posts.Load())
			}
			if tc.dispatchStatus != 0 {
				if result != nil || result.Report() != nil || gets.Load() != 0 {
					t.Fatal("rejected dispatch produced a result or polled", result, gets.Load())
				}
				return
			}
			if result == nil || result.Complete || result.JobID != tc.wantJobID || result.State != tc.wantState {
				t.Fatal("lost partial operation details", result, err)
			}
			report := result.Report()
			if report.Complete || report.Result != nil || tc.wantJobID != "" && (report.JobID != tc.wantJobID || report.State != tc.wantState) {
				t.Fatal("lost recovery output", report)
			}
		})
	}
}
