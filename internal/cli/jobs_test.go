package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestInvalidWaitLimitsDoNotContactServerOrCreateBackups(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	srv := grampsfake.New(t)
	dir := filepath.Join(t.TempDir(), "backups")
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json")}
	for _, limit := range []string{"0s", "-1s"} {
		for _, args := range [][]string{{"server-job", "wait", "t1"}, {"backup", dir}} {
			_, _, err := execute(t, "", append(append(append([]string{}, base...), args...), "--max-wait", limit)...)
			if err == nil || ExitCode(err) != ExitUsage || !strings.HasSuffix(err.Error(), `for "--max-wait" flag: must be positive`) {
				t.Fatalf("invalid wait accepted or validated too late: %v %s: %v", args, limit, err)
			}
		}
	}
	if len(srv.Requests()) != 0 {
		t.Fatalf("invalid wait made %d requests", len(srv.Requests()))
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("invalid wait created a backup directory: %v", err)
	}
}

type closedStdoutReader struct{}

func (closedStdoutReader) Write([]byte) (int, error) { return 0, syscall.EPIPE }

func TestFailedJobPreservesErrorWhenPresentingItsStatus(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", grampsfake.Token)
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tasks/t1" {
			t.Error("unexpected request:", r.URL.Path)
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"FAILURE","info":"worker stopped"}`))
	}))
	defer server.Close()
	base := []string{"--url", server.URL, "--error-format", "json", "server-job", "wait", "t1"}
	for _, tc := range []struct {
		filter string
		stdout io.Writer
		want   int
	}{
		{filter: "false", want: ExitStatusFailure},
		{filter: "empty", want: ExitStatusFailure},
		{filter: `error("invalid projection")`, want: ExitStatusFailure},
		{filter: ".", stdout: closedStdoutReader{}, want: ExitStatusFailure},
		{stdout: closedStdoutReader{}, want: ExitFailure},
	} {
		args := append([]string(nil), base...)
		if tc.filter != "" {
			args = append(args, "--jq", tc.filter, "-e")
		}
		stdout := tc.stdout
		if stdout == nil {
			stdout = io.Discard
		}
		var diagnostic bytes.Buffer
		err := Run(t.Context(), "test", args, Streams{Out: stdout, Err: &diagnostic}, environment(t))
		var report resource.Object
		if ExitCode(err) != tc.want || jsoninput.Decode(diagnostic.Bytes(), &report) != nil || report.Obj("error").Str("code") != "command" || !strings.Contains(diagnostic.String(), "worker stopped") {
			t.Fatalf("failed job with filter %q returned exit %d and diagnostic %s: %v", tc.filter, ExitCode(err), diagnostic.String(), err)
		}
	}
}
