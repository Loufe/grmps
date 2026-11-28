package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestSearchIndexDispatchAndJobRecovery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"dispatch", "wait", "failed", "synchronous", "semantic unavailable"} {
		t.Run(mode, func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", "token")
			var posts, gets atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/metadata/":
					testcheck.Check(t).Result(fmt.Fprint(w, `{"gramps_webapi":{"version":"3.23.1"},"database":{"name":"Native tree"},"search":{"sifts":{"version":"1","count":2,"count_semantic":null,"semantic_index_stale":true}},"server":{"semantic_search":false},"object_counts":{"people":2}}`))
				case "GET /api/metadata/server/":
					testcheck.Check(t).Result(fmt.Fprint(w, `{"server":{"semantic_search":false},"gramps_webapi":{"version":"3.23.1"}}`))
				case "POST /api/search/index/":
					posts.Add(1)
					if r.URL.Query().Get("full") != "true" || r.URL.Query().Get("semantic") != "false" {
						t.Error("native reindex options changed", r.URL.Query())
					}
					if mode == "synchronous" {
						w.WriteHeader(201)
					} else {
						testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"index-job"}}`))
					}
				case "GET /api/tasks/index-job":
					gets.Add(1)
					if mode == "failed" {
						testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"index-job","state":"FAILURE","info":"index database unavailable"}`))
					} else {
						testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"index-job","state":"SUCCESS","result_object":null}`))
					}
				default:
					t.Errorf("unexpected index request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			config := filepath.Join(t.TempDir(), "session")
			release, err := lock.Write(t.Context(), testSharedWriteLockPath(t), lock.Owner{}, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			base := []string{"--url", server.URL, "--config", config, "--lock-timeout", "0", "search-index"}
			out, _, err := execute(t, "", append(append([]string{}, base...), "status")...)
			if err != nil || !strings.Contains(out, `"semantic_index_stale":true`) {
				t.Fatal("status inferred unsupported freshness", out, err)
			}
			args := append(append([]string{}, base...), "rebuild", "--full")
			if mode == "semantic unavailable" {
				args = append(args, "--semantic")
			} else if mode != "dispatch" {
				args = append(args, "--wait")
			}
			out, _, err = execute(t, "", args...)
			if mode == "semantic unavailable" {
				if err == nil || posts.Load() != 0 {
					t.Fatal("unsupported semantic rebuild dispatched", err, posts.Load())
				}
				return
			}
			if posts.Load() != 1 {
				t.Fatal("reindex repeated dispatch", posts.Load())
			}
			if mode == "failed" {
				if err == nil || !strings.Contains(out, `"job_id":"index-job"`) || !strings.Contains(out, `"state":"FAILURE"`) {
					t.Fatal("failed reindex lost recovery", out, err)
				}
				return
			}
			if err != nil {
				t.Fatal(out, err)
			}
			if mode == "dispatch" {
				if gets.Load() != 0 || !strings.Contains(out, `"complete":false`) {
					t.Fatal("default reindex waited", out, gets.Load())
				}
			} else if !strings.Contains(out, `"status_verified":true`) {
				t.Fatal("completed reindex lost status", out)
			}
		})
	}
}
