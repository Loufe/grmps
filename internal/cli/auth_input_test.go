package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestPasswordStdinRejectsOversizedInputBeforeLogin(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"synthetic-access","refresh_token":"synthetic-refresh"}`))
	}))
	defer server.Close()
	for _, suffix := range []string{"SECRET_SUFFIX", "\r\n"} {
		t.Run(fmt.Sprintf("suffix bytes %d", len(suffix)), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.json")
			out, diagnostics, err := execute(t, strings.Repeat("x", 1<<20)+suffix, "--url", server.URL, "--config", path, "auth", "login", "--username", "tester", "--password", "@-")
			if err == nil || !strings.Contains(err.Error(), "password input exceeds 1 MiB") || calls.Load() != 0 {
				t.Fatalf("oversized password reached login: calls=%d, %v", calls.Load(), err)
			}
			if strings.Contains(out+diagnostics, "SECRET_SUFFIX") {
				t.Fatal("oversized password appeared in diagnostics")
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("rejected password saved a session: %v", err)
			}
		})
	}
}

func TestPasswordStdinPreservesWhitespaceAndAcceptsSizeBoundary(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	var received string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		var credentials map[string]string
		if err := json.NewDecoder(r.Body).Decode(&credentials); err != nil {
			t.Error(err)
		}
		received = credentials["password"]
		testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"synthetic-access","refresh_token":"synthetic-refresh"}`))
	}))
	defer server.Close()
	for _, input := range []string{"  password\t \r\n", strings.Repeat("x", 1<<20)} {
		path := filepath.Join(t.TempDir(), "session.json")
		if _, _, err := execute(t, input, "--url", server.URL, "--config", path, "auth", "login", "--username", "tester", "--password", "@-"); err != nil {
			t.Fatal(err)
		}
		if received != strings.TrimRight(input, "\r\n") {
			t.Fatal("password bytes changed")
		}
	}
}

func TestRunLoginSavesSessionReportedByStatus(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"synthetic-access","refresh_token":"synthetic-refresh"}`))
	}))
	defer server.Close()
	a := &app{env: environment(t), serverURL: server.URL, configPath: filepath.Join(t.TempDir(), "session.json"), timeout: time.Second}
	var diagnostics bytes.Buffer
	if err := a.runLogin(t.Context(), strings.NewReader("secret\n"), &diagnostics, loginOptions{username: "tester", password: "@-"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diagnostics.String(), "Logged in as tester") || strings.Contains(diagnostics.String(), "secret") {
		t.Fatalf("login diagnostics = %q", diagnostics.String())
	}
	status, err := a.runAuthStatus(t.Context(), authStatusOptions{})
	if err != nil || status.Username != "tester" || status.Credentials != "saved session" || status.Config != a.configPath {
		t.Fatal("status does not describe the saved login", status, err)
	}
	diagnostics.Reset()
	if err := a.runLogout(t.Context(), &diagnostics); err != nil || !strings.Contains(diagnostics.String(), "Local session removed") {
		t.Fatal("logout", diagnostics.String(), err)
	}
	if _, err := os.Stat(a.configPath); !os.IsNotExist(err) {
		t.Fatal("logout kept the session", err)
	}
}

func TestLoginWithoutUsernameOrPasswordTerminalIsUsageError(t *testing.T) {
	t.Parallel()
	for _, options := range []loginOptions{{}, {username: "tester"}} {
		a := &app{env: environment(t), serverURL: "http://127.0.0.1:1", timeout: time.Second}
		if err := a.runLogin(t.Context(), strings.NewReader(""), io.Discard, options); ExitCode(err) != ExitUsage {
			t.Fatal("missing login credential input was not a usage error", options.username, err)
		}
	}
}

func TestLoginCredentialDiagnosticsPreserveWriteFailures(t *testing.T) {
	t.Parallel()
	input := bytes.NewBufferString("tester\n")
	a := &app{env: environment(t), serverURL: "http://127.0.0.1:1", timeout: time.Second}
	err := a.runLogin(t.Context(), input, brokenOutput{}, loginOptions{})
	if !errors.Is(err, io.ErrClosedPipe) || input.String() != "tester\n" {
		t.Fatal("failed prompt consumed credentials or lost its write error", input.String(), err)
	}
}
