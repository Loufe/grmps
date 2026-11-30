package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestReportsNativeOptionsAndArtifactRecovery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"queued", "synchronous", "failed", "dispatch"} {
		t.Run(mode, func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", "token")
			server, posts, downloads := reportArtifactServer(t, mode)
			defer server.Close()
			base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "session"), "report", "generate", "summary", "--options", `{"pid":"I1","maxgen":"2"}`, "--option", "maxgen=4", "--locale", "en"}
			file := filepath.Join(t.TempDir(), "report.pdf")
			args := append([]string{}, base...)
			if mode != "dispatch" {
				args = append(args, "--output", file)
			}
			out, _, err := execute(t, "", args...)
			var result resource.Object
			if jsoninput.Decode([]byte(out), &result) != nil || posts.Load() != 1 {
				t.Fatal(out, err, posts.Load())
			}
			if mode == "failed" {
				if err == nil || result.Str("job_id") != "report-job" || result.Str("state") != "FAILURE" {
					t.Fatal("lost recovery ID", out, err)
				}
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatal("failed report left a file", err)
				}
				return
			}
			if err != nil {
				t.Fatal(out, err)
			}
			if mode == "dispatch" {
				if result["complete"] != false || result.Str("job_id") != "report-job" || downloads.Load() != 0 {
					t.Fatal(out)
				}
				return
			}
			data, _ := os.ReadFile(file)
			if string(data) != "%PDF-unchanged\x00\xff" || result["downloaded"] != true {
				t.Fatal("artifact bytes changed", out, string(data))
			}
			if _, _, err := execute(t, "", args...); err == nil || posts.Load() != 1 || downloads.Load() != 1 {
				t.Fatal("existing file dispatched/consumed another result", err, posts.Load(), downloads.Load())
			}
		})
	}
}

func TestReportRejectsUnsupportedOptionsBeforeDispatch(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		if r.Method != "GET" {
			t.Error("invalid option dispatched a report")
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"id":"summary","options_dict":{"maxgen":3}}`))
	}))
	defer server.Close()
	for _, tc := range []struct {
		options string
		local   bool
	}{{`{"maxgen":3}`, true}, {`{"unknown":"yes"}`, false}, {`{"of":"/tmp/remote"}`, true}} {
		out, _, err := execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "session"), "report", "generate", "summary", "--options", tc.options)
		if err == nil || tc.local && out != "" || !tc.local && !strings.Contains(out, `"complete":false`) {
			t.Fatal(out, err)
		}
	}
}

func reportArtifactServer(t *testing.T, mode string) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var posts, downloads atomic.Int32
	artifact := map[string]any{"file_name": "file.pdf", "file_type": ".pdf", "url": "/api/reports/summary/file/processed/file.pdf"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		var err error
		switch r.Method + " " + r.URL.Path {
		case "GET /api/reports/summary":
			_, err = fmt.Fprint(w, `{"id":"summary","options_dict":{"off":"pdf","pid":"I1","maxgen":3},"options_help":{"off":["","Format",["pdf","odt"]]}}`)
		case "POST /api/reports/summary/file":
			posts.Add(1)
			var options resource.Object
			if jsoninput.Decode([]byte(r.URL.Query().Get("options")), &options) != nil || options.Str("pid") != "I1" || options.Str("maxgen") != "4" || r.URL.Query().Get("locale") != "en" {
				t.Error("native report options changed", r.URL.Query())
			}
			if mode == "synchronous" {
				err = json.NewEncoder(w).Encode(artifact)
			} else {
				_, err = fmt.Fprint(w, `{"task":{"id":"report-job"}}`)
			}
		case "GET /api/tasks/report-job":
			if mode == "dispatch" {
				t.Error("default dispatch polled the job")
			}
			if mode == "failed" {
				_, err = fmt.Fprint(w, `{"task_id":"report-job","state":"FAILURE","info":"bad person"}`)
			} else {
				err = json.NewEncoder(w).Encode(map[string]any{"task_id": "report-job", "state": "SUCCESS", "result_object": artifact})
			}
		case "GET /api/reports/summary/file/processed/file.pdf":
			downloads.Add(1)
			w.Header().Set("Content-Type", "application/pdf")
			_, err = w.Write([]byte("%PDF-unchanged\x00\xff"))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
		if err != nil {
			t.Error(err)
		}
	}))
	return server, &posts, &downloads
}
