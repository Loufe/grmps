package job

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNativeOperationResultRequirements(t *testing.T) {
	for _, queued := range []bool{false, true} {
		for _, emptySuccess := range []bool{false, true} {
			for _, body := range []string{"", `null`, `[]`, `false`, `9007199254740993`} {
				t.Run(fmt.Sprintf("queued=%t/empty=%t/body=%s", queued, emptySuccess, body), func(t *testing.T) {
					var posts, gets atomic.Int32
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						switch r.Method + " " + r.URL.Path {
						case "POST /api/operation":
							posts.Add(1)
							if queued {
								testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"job-1"}}`))
							} else {
								testcheck.Check(t).Result(fmt.Fprint(w, body))
							}
						case "GET /api/tasks/job-1":
							gets.Add(1)
							testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"job-1","state":"SUCCESS"`))
							if body != "" {
								testcheck.Check(t).Result(fmt.Fprint(w, `,"result_object":`+body))
							}
							testcheck.Check(t).Result(fmt.Fprint(w, `}`))
						default:
							t.Error("unexpected request", r.Method, r.URL.Path)
							w.WriteHeader(500)
						}
					}))
					defer server.Close()
					client, writer, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic"}}})
					result, err := NativeOperation(t.Context(), client, writer.Do, "operation", nil, NativeOptions{Wait: true, MaxWait: time.Second, PollInterval: time.Millisecond}, emptySuccess)
					wantError := !emptySuccess && (body == "" || body == "null")
					if (err != nil) != wantError || posts.Load() != 1 || queued && gets.Load() != 1 || !queued && gets.Load() != 0 {
						t.Fatal("result policy or single dispatch changed", result, err, posts.Load(), gets.Load())
					}
					if queued && result.JobID != "job-1" {
						t.Fatal("lost recovery ID", result)
					}
					if result.Complete == wantError {
						t.Fatal("completion not retained", result)
					}
					if queued && result.State != "SUCCESS" {
						t.Fatal("missing result lost the successful native job state", result)
					}
					report := result.Report()
					if wantResult := !wantError && (queued || body != ""); (report.Result != nil) != wantResult {
						t.Fatal("empty response or null result changed output presence", report)
					}
					if body == "9007199254740993" && fmt.Sprint(result.Result) != body {
						t.Fatal("numeric precision lost", result)
					}
				})
			}
		}
	}
}

func TestInvalidJobIDsNeverReachObservation(t *testing.T) {
	var posts, gets atomic.Int32
	var dispatchBody atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			testcheck.Check(t).Result(fmt.Fprint(w, dispatchBody.Load().(string)))
		} else {
			gets.Add(1)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	client, writer, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic"}}})
	runtime := Runtime{Client: client}
	for _, id := range invalidJobIDs {
		t.Run(fmt.Sprintf("%q", id), func(t *testing.T) {
			if _, err := runtime.Get(t.Context(), id); err == nil {
				t.Fatal("invalid direct job ID accepted", id)
			}
			body, _ := json.Marshal(namedObject{"task": namedObject{"id": id}})
			dispatchBody.Store(string(body))
			for _, wait := range []bool{false, true} {
				before := posts.Load()
				_, err := NativeOperation(t.Context(), client, writer.Do, "operation", nil, NativeOptions{Wait: wait, MaxWait: time.Second, PollInterval: time.Millisecond}, true)
				if err == nil || !strings.Contains(err.Error(), "inspect native jobs") || posts.Load() != before+1 {
					t.Fatal("invalid dispatch envelope accepted or dispatched twice", err)
				}
			}
			if gets.Load() != 0 {
				t.Fatal("invalid ID reached job observation", gets.Load())
			}
		})
	}
}

func TestNativeOperationNonwaitingKeepsJobWithoutPolling(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("nonwaiting operation polled", r.Method, r.URL.Path)
		}
		posts.Add(1)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"job-1"}}`))
	}))
	defer server.Close()
	client, writer, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic"}}})
	result, err := NativeOperation(t.Context(), client, writer.Do, "operation", nil, NativeOptions{MaxWait: time.Second, PollInterval: time.Millisecond}, false)
	if err != nil || result.JobID != "job-1" || result.Complete || result.State != "PENDING" || posts.Load() != 1 {
		t.Fatal("nonwaiting dispatch changed", result, err, posts.Load())
	}
}
