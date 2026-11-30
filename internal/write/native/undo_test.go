package native

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
)

const undoTransaction = `[{"type":"update","_class":"Note","handle":"n1","old":{"_class":"Note","handle":"n1","gramps_id":"N1","text":{"string":"New"}},"new":{"_class":"Note","handle":"n1","gramps_id":"N1","text":{"string":"Old"}}}]`

// undoServer answers POST …/undo with reply and the job with state.
func undoServer(t *testing.T, reply, state string) (write.Runtime, *atomic.Int32, *string) {
	t.Helper()
	var posts atomic.Int32
	var query string
	writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/transactions/history/42":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"id":42,"changes":[]}`))
		case "GET /api/transactions/history/42/undo":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"transaction_id":42,"can_undo_without_force":false,"conflicts_count":1}`))
		case "POST /api/transactions/history/42/undo":
			posts.Add(1)
			query = r.URL.RawQuery
			testcheck.Check(t).Result(fmt.Fprint(w, reply))
		case "GET /api/tasks/job-one":
			switch state {
			case "refused":
				w.WriteHeader(http.StatusForbidden)
				return
			case "lost":
				testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"job-one","state":"FAILURE","status":"lost","info":"The task stopped responding and was abandoned","result_object":"The task stopped responding and was abandoned"}`))
				return
			}
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"task_id":"job-one","state":%q,"info":"Object has changed","result_object":%s}`, state, undoTransaction))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	})
	return write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock")), &posts, &query
}

func undoOptions() UndoOptions {
	return UndoOptions{ID: "42", Job: job.NativeOptions{Wait: true, MaxWait: time.Second, PollInterval: time.Millisecond}}
}

func TestUndoDryRunShowsTheServerCheckWithoutDispatch(t *testing.T) {
	runtime, posts, _ := undoServer(t, "", "")
	options := undoOptions()
	options.DryRun = true
	result, err := Undo(t.Context(), runtime, options)
	if err != nil || writetest.Document(t, result.Value).Obj("check")["can_undo_without_force"] != false || writetest.Document(t, result.Value).Obj("transaction").Str("id") != "42" || posts.Load() != 0 {
		t.Fatal(result, err)
	}
}

func TestUndoReportsTheServerTransaction(t *testing.T) {
	for _, mode := range []string{"synchronous", "job"} {
		t.Run(mode, func(t *testing.T) {
			reply := undoTransaction
			if mode == "job" {
				reply = `{"task":{"id":"job-one"}}`
			}
			runtime, posts, query := undoServer(t, reply, "SUCCESS")
			options := undoOptions()
			options.Force = true
			result, err := Undo(t.Context(), runtime, options)
			if err != nil || result.Outcome.Outcome != "updated" || !result.Outcome.Verified || len(result.Diff) != 1 || writetest.Document(t, result.Value)["undone"] != true || posts.Load() != 1 {
				t.Fatal(result, err)
			}
			if !strings.Contains(*query, "force=true") {
				t.Fatal("undo did not pass --force", *query)
			}
		})
	}
}

func TestUndoReportsUnfinishedAndFailedJobs(t *testing.T) {
	for _, mode := range []string{"no wait", "timeout", "poll refused", "lost", "failure"} {
		t.Run(mode, func(t *testing.T) {
			state := map[string]string{"no wait": "PENDING", "timeout": "PENDING", "poll refused": "refused", "lost": "lost", "failure": "FAILURE"}[mode]
			runtime, _, query := undoServer(t, `{"task":{"id":"job-one"}}`, state)
			options := undoOptions()
			options.Job.Wait = mode != "no wait"
			options.Job.MaxWait = 50 * time.Millisecond
			result, err := Undo(t.Context(), runtime, options)
			var unknown *write.OutcomeError
			switch mode {
			case "no wait":
				if err != nil || result.Outcome.Outcome != "started" || writetest.Document(t, result.Value).Str("job_id") != "job-one" || !strings.Contains(*query, "force=false") {
					t.Fatal(result, err)
				}
			case "timeout", "poll refused", "lost":
				if !errors.As(err, &unknown) || unknown.Result.Outcome != "uncertain" || writetest.Document(t, unknown.Details).Str("job_id") != "job-one" || !strings.Contains(unknown.Result.Recovery[0], "server-job wait job-one") {
					t.Fatal(result, err)
				}
			case "failure":
				if err == nil || errors.As(err, &unknown) || !strings.Contains(err.Error(), "Object has changed") {
					t.Fatal(result, err)
				}
			}
		})
	}
}
