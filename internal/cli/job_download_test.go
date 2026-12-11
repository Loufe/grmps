package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestJobDownloadWaitsForExistingWorkAndKeepsBinary(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	var requests, polls atomic.Int32
	payload := []byte{0xff, 0, 10, 13, 0xfe}
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" {
			t.Error("job command changed server work", r.Method)
		}
		switch r.URL.Path {
		case "/api/tasks/t1":
			if polls.Add(1) < 3 {
				testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"PROGRESS"}`))
			} else {
				testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"SUCCESS","result_object":{"url":"/api/media/archive/a.zip"}}`))
			}
		case "/api/media/archive/a.zip":
			testcheck.Check(t).Result(w.Write(payload))
		default:
			t.Error("wrong download request", r.URL.Path)
		}
	}))
	defer server.Close()
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "server-job", "download", "t1"}
	destination := filepath.Join(t.TempDir(), "result.zip")
	args := append(append([]string{}, base...), "--output", destination)
	out, _, err := execute(t, "", args...)
	if err == nil || !strings.Contains(out, `"downloaded":false`) {
		t.Fatal("pending job downloaded or lost status", out, err)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("pending job left empty destination", err)
	}
	out, _, err = execute(t, "", append(args, "--wait", "--poll-interval", "1ms")...)
	var result resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result["downloaded"] != true || result.Str("bytes") != "5" {
		t.Fatal("server-job download failed", out, err)
	}
	saved, _ := os.ReadFile(destination)
	if !bytes.Equal(saved, payload) {
		t.Fatal("download altered bytes")
	}
	before := requests.Load()
	if _, _, err := execute(t, "", args...); err == nil || requests.Load() != before {
		t.Fatal("existing destination contacted server", err)
	}
	out, _, err = execute(t, "", append(append([]string{}, base...), "--output", "-")...)
	if err != nil || !bytes.Equal([]byte(out), payload) {
		t.Fatal("raw stdout altered artifact", out, err)
	}
}

// S3 storage answers a media archive download with a presigned URL, which is
// fetched without the session's token; no other artifact is redirected, and a
// storage failure names the storage host.
func TestJobDownloadFollowsOnlyAMediaArchiveRedirectWithoutCredentials(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		artifact    string
		unreachable bool
		want        string
	}{
		"archive":     {artifact: "/api/media/archive/a.zip"},
		"report":      {artifact: "/api/reports/r/file/processed/f.pdf", want: "redirect refused"},
		"unreachable": {artifact: "/api/media/archive/a.zip", unreachable: true},
	} {
		t.Run(name, func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", "token")
			var fetched atomic.Int32
			storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fetched.Add(1)
				if r.Header.Get("Authorization") != "" || r.URL.Query().Get("X-Amz-Signature") != "signed" {
					t.Error("presigned download carried credentials or lost its signature", r.Header, r.URL)
				}
				testcheck.Check(t).Result(fmt.Fprint(w, "archive"))
			}))
			storageHost := storage.Listener.Addr().String()
			if tc.unreachable {
				storage.Close()
				tc.want = "on " + storageHost + " failed"
			} else {
				defer storage.Close()
			}
			server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/tasks/t1" {
					testcheck.Check(t).Result(fmt.Fprintf(w, `{"task_id":"t1","state":"SUCCESS","result_object":{"url":%q}}`, tc.artifact))
					return
				}
				http.Redirect(w, r, "http://"+storageHost+"/bucket/a.zip?X-Amz-Signature=signed", http.StatusTemporaryRedirect)
			}))
			defer server.Close()
			out, _, err := execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "server-job", "download", "t1", "--output", "-")
			if tc.want == "" && (err != nil || out != "archive" || fetched.Load() != 1) || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || fetched.Load() != 0) {
				t.Fatal("artifact redirect handled wrongly", out, err, fetched.Load())
			}
		})
	}
}

func TestJobDownloadTimeoutAndFailureNeverRestartWork(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"FAILURE", "REVOKED", "PROGRESS", "slow artifact", "lost"} {
		t.Run(mode, func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", "token")
			server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("job monitoring mutated work", r.Method)
				}
				if r.URL.Path == "/api/tasks/t1" {
					if mode == "slow artifact" {
						testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"SUCCESS","result_object":{"url":"/api/media/archive/a.zip"}}`))
						return
					}
					if mode == "lost" {
						// An abandoned export only failed; it wrote nothing.
						testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","name":"gramps_webapi.api.tasks.export_db","state":"FAILURE","status":"lost","info":"disk full"}`))
						return
					}
					testcheck.Check(t).Result(fmt.Fprintf(w, `{"task_id":"t1","state":%q,"info":"disk full"}`, mode))
					return
				}
				select {
				case <-r.Context().Done():
				case <-time.After(time.Minute):
					testcheck.Check(t).Result(fmt.Fprint(w, "late artifact"))
				}
			}))
			defer server.Close()
			destination := filepath.Join(t.TempDir(), "result.zip")
			out, _, err := execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "--timeout", "10s", "server-job", "download", "t1", "--output", destination, "--wait", "--max-wait", "1s", "--poll-interval", "5ms")
			if err == nil || !strings.Contains(out, `"job_id":"t1"`) || !strings.Contains(out, `"downloaded":false`) {
				t.Fatal("job failure lost its receipt", out, err)
			}
			if mode == "PROGRESS" || mode == "slow artifact" {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("job ignored deadline", err)
				}
			} else if !strings.Contains(err.Error(), "disk full") || mode == "lost" && (!strings.Contains(err.Error(), "abandoned") || strings.Contains(err.Error(), "changed the tree")) {
				t.Fatal("job failure reason lost", err)
			}
			if _, err := os.Stat(destination); !os.IsNotExist(err) {
				t.Fatal("job failure retained partial file", err)
			}
		})
	}
}

func TestJobDownloadStreamsPastRequestTimeoutWithinMaxWait(t *testing.T) {
	t.Parallel()
	// The first stream lasts over a second. The second reaches max-wait before the one-second idle timeout.
	for _, tc := range []struct {
		name         string
		maxWait      string
		chunks       int
		wantDeadline bool
	}{
		{name: "steady artifact outlasts --timeout", maxWait: "10s", chunks: 28},
		{name: "--max-wait bounds the transfer", maxWait: "750ms", chunks: 100, wantDeadline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", "token")
			var downloads atomic.Int32
			server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/tasks/t1" {
					testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"SUCCESS","result_object":{"url":"/api/media/archive/a.zip"}}`))
					return
				}
				downloads.Add(1)
				for range tc.chunks {
					testcheck.Check(t).Result(w.Write([]byte("chunk")))
					w.(http.Flusher).Flush()
					select {
					case <-r.Context().Done():
						return
					case <-time.After(50 * time.Millisecond):
					}
				}
			}))
			defer server.Close()
			destination := filepath.Join(t.TempDir(), "result.zip")
			out, _, err := execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "--timeout", "1s", "server-job", "download", "t1", "--output", destination, "--max-wait", tc.maxWait)
			if downloads.Load() != 1 {
				t.Fatal("artifact download was retried", downloads.Load())
			}
			if tc.wantDeadline {
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(out, `"downloaded":false`) {
					t.Fatal("transfer ignored --max-wait", out, err)
				}
				if _, err := os.Stat(destination); !os.IsNotExist(err) {
					t.Fatal("bounded transfer retained a partial file", err)
				}
				return
			}
			saved, _ := os.ReadFile(destination)
			if err != nil || !strings.Contains(out, `"downloaded":true`) || len(saved) != 5*tc.chunks {
				t.Fatal("steady artifact hit the per-request timeout", out, err, len(saved))
			}
		})
	}
}

// An empty output is invalid input, refused before the job is observed.
func TestJobDownloadRefusesAnEmptyOutputBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	_, _, err := execute(t, "", append(slices.Clone(base), "server-job", "download", "t1", "--output", "")...)
	if ExitCode(err) != ExitUsage || err.Error() != "output destination is required" {
		t.Fatal("empty download output lost its usage classification", err)
	}
	if len(fake.Requests()) != 0 {
		t.Fatal("empty download output reached the server", fake.Requests())
	}
}
