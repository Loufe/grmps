package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestJSONErrorsDistinguishNetworkPolicyFromAccountPermissions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ message, code string }{
		{"Sandbox policy blocks local/private network addresses.", "network_policy"},
		{"Forbidden", "forbidden"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			_, base := recordServer(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, tc.message, http.StatusForbidden)
			}))
			defer srv.Close()
			base[1] = srv.URL
			out, diagnostic, err := execute(t, "", append(base, "--error-format", "json", "status")...)
			var result resource.Object
			var apiErr *gramps.APIError
			if out != "" || !errors.As(err, &apiErr) || jsoninput.Decode([]byte(diagnostic), &result) != nil || result.Obj("error").Str("code") != tc.code || result.Obj("error").Obj("request").Str("status") != "403" {
				t.Fatalf("incorrect JSON error: %s, %s, %v", out, diagnostic, err)
			}
			if tc.code == "network_policy" && strings.Contains(diagnostic, "auth status") {
				t.Fatal("network block blamed account permissions", diagnostic)
			}
			if tc.code == "forbidden" && !strings.Contains(diagnostic, "auth status --check") {
				t.Fatal("forbidden request lost account diagnostic", diagnostic)
			}
		})
	}
}

func TestJSONErrorsIncludeParsingAndValidationFailures(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	for _, args := range [][]string{
		{"people", "get"},
		{"people", "list", "--unknown-flag"},
		{"sources", "create", "--set", "title=Never written", "--jq", ".["},
	} {
		out, diagnostic, err := execute(t, "", append(append(base, "--error-format", "json"), args...)...)
		var result resource.Object
		if err == nil || out != "" || jsoninput.Decode([]byte(diagnostic), &result) != nil || result.Obj("error").Str("code") != "invalid_input" || len(server.Requests()) != 0 {
			t.Fatalf("validation failure not reported before requests: %v: %s, %s, %v", args, out, diagnostic, err)
		}
	}
}

func TestFormattingFailureReportsCompletedWritesWithoutPartialStdout(t *testing.T) {
	t.Parallel()
	for _, raw := range []bool{false, true} {
		t.Run(map[bool]string{false: "summary", true: "raw"}[raw], func(t *testing.T) {
			server, base := recordServer(t)
			args := append(slices.Clone(base), "sources", "create", "--set", "title=Register", "--jq", `.handle, error("stop")`, "--error-format", "json")
			if raw {
				args = append(args, "--result", "record")
			}
			out, diagnostic, err := execute(t, "", args...)
			var result resource.Object
			if err == nil || out != "" || jsoninput.Decode([]byte(diagnostic), &result) != nil || result.Obj("error").Str("code") != "output" || result["execution_completed"] != true || result.Str("outcome") != "created" || result["verified"] != true {
				t.Fatalf("committed write was obscured by formatting: %s, %s, %v", out, diagnostic, err)
			}
			created := server.Records(resource.Sources)
			affected := resource.List(result["affected"])
			if len(created) != 1 || len(affected) != 1 || affected[0].Str("handle") != created[0].Str("handle") || len(mutations(server.Requests())) != 1 || !strings.Contains(diagnostic, "write execution already completed") {
				t.Fatal("missing recovery identity or write repeated", diagnostic)
			}
		})
	}
}

type brokenOutput struct{}

func (brokenOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestOutputIOFailurePreservesCauseAndCompletedWrite(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	var diagnostic bytes.Buffer
	err := Run(context.Background(), "test", append(base, "sources", "create", "--set", "title=Register", "--error-format", "json"), Streams{Out: brokenOutput{}, Err: &diagnostic}, environment(t))
	var result resource.Object
	if !errors.Is(err, io.ErrClosedPipe) || jsoninput.Decode(diagnostic.Bytes(), &result) != nil || result.Str("outcome") != "created" || result["execution_completed"] != true || len(server.Records(resource.Sources)) != 1 {
		t.Fatalf("write lost after output I/O failure: %s, %v", diagnostic.String(), err)
	}
}

func TestDiagnosticWriteFailurePreservesCommandError(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			err := Run(t.Context(), "test", []string{"--error-format", format, "--unknown-flag"}, Streams{Err: brokenOutput{}}, environment(t))
			if !errors.Is(err, io.ErrClosedPipe) || ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), "unknown flag") {
				t.Fatal("diagnostic failure obscured the command error or write failure", err)
			}
		})
	}
}
