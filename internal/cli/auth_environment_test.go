package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

const environmentPassword = "PASSWORD_SENTINEL"

// signInServer is a fake that signs in assistant with environmentPassword,
// with GRAMPS_URL, GRAMPS_USERNAME and GRAMPS_PASSWORD set for it.
func signInServer(t *testing.T) *grampsfake.Server {
	t.Helper()
	env := cleanEnvironment(t)
	server := grampsfake.New(t)
	server.AddUser("assistant", environmentPassword)
	setEnv(t, "GRAMPS_URL", server.URL)
	setEnv(t, "GRAMPS_USERNAME", "assistant")
	setEnv(t, "GRAMPS_PASSWORD", environmentPassword)
	t.Cleanup(func() { checkNoPasswordSaved(t, env.getenv("GRAMPS_CONFIG_DIR")) })
	return server
}

// signIns counts the fake's sign-in requests.
func signIns(server *grampsfake.Server) int {
	count := 0
	for _, request := range server.Requests() {
		if request.Method == "POST" && request.Path == "/api/token/" {
			count++
		}
	}
	return count
}

// checkNoPasswordSaved fails if any file under dir holds the password.
func checkNoPasswordSaved(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), environmentPassword) {
			t.Errorf("%s holds the password", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// environmentSessions are the sign-in session files saved in the test's configuration directory.
func environmentSessions(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(testEnv(t).getenv("GRAMPS_CONFIG_DIR"), "environment-*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// environmentSession is the test's one sign-in session file.
func environmentSession(t *testing.T) string {
	t.Helper()
	paths := environmentSessions(t)
	if len(paths) != 1 {
		t.Fatal("want one sign-in session", paths)
	}
	return paths[0]
}

func TestEnvironmentSignInSavesItsOwnSessionAndReusesIt(t *testing.T) {
	t.Parallel()
	server := signInServer(t)
	personal := filepath.Join(testEnv(t).getenv("GRAMPS_CONFIG_DIR"), "config.json")
	saved := config.Config{URL: "https://gramps.example.org/api/", Username: "alex", Tokens: gramps.Tokens{Access: "personal-access", Refresh: "personal-refresh"}}
	if err := config.Save(personal, saved); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, diagnostics, err := execute(t, "", "--verbose", "people", "list")
		if err != nil || strings.Contains(out+diagnostics, environmentPassword) {
			t.Fatal("people list with environment credentials", err, diagnostics)
		}
	}
	if signIns(server) != 1 {
		t.Fatal("second run signed in again", signIns(server))
	}
	session, err := config.Load(t.Context(), environmentSession(t))
	if err != nil || session.Username != "assistant" || session.Tree != "fake-tree" || session.Tokens.Refresh == "" {
		t.Fatal("sign-in was not saved", err)
	}
	if kept, err := config.Load(t.Context(), personal); err != nil || kept != saved {
		t.Fatal("sign-in replaced the personal session", err)
	}
	out, _, err := execute(t, "", "auth", "status", "--check")
	var status map[string]string
	if err != nil || json.Unmarshal([]byte(out), &status) != nil || status["credentials"] != "GRAMPS_USERNAME and GRAMPS_PASSWORD" || status["username"] != "assistant" || status["config"] != environmentSession(t) || status["server_user"] == "" {
		t.Fatal("auth status does not report the environment", out, err)
	}
}

func TestEnvironmentSignInReplacesUnusableSessionOnce(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		change func(*testing.T, *grampsfake.Server)
		fails  bool
	}{
		{"refresh expired", func(_ *testing.T, server *grampsfake.Server) { server.ExpireTokens() }, false},
		{"refresh revoked", func(_ *testing.T, server *grampsfake.Server) { server.RevokeTokens() }, false},
		{"session removed", func(t *testing.T, _ *grampsfake.Server) {
			if err := os.Remove(environmentSession(t)); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"new login refused", func(_ *testing.T, server *grampsfake.Server) {
			server.ExpireTokens()
			server.Override("GET /api/people/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
				w.WriteHeader(http.StatusUnauthorized)
			})
		}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := signInServer(t)
			if _, _, err := execute(t, "", "people", "list"); err != nil {
				t.Fatal(err)
			}
			test.change(t, server)
			_, _, err := execute(t, "", "people", "list")
			if (err != nil) != test.fails || signIns(server) != 2 {
				t.Fatal("unusable session was not replaced by one sign-in", signIns(server), err)
			}
			session, loadErr := config.Load(t.Context(), environmentSession(t))
			if loadErr != nil || session.Username != "assistant" || session.Tokens.Access == grampsfake.Token {
				t.Fatal("new sign-in was not saved", loadErr)
			}
		})
	}
}

func TestEnvironmentSignInRefusals(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, username, password, message string
		noServer                          bool
		exit                              int
	}{
		{"wrong password", "assistant", "wrong-" + environmentPassword, "sign-in as assistant was refused; check GRAMPS_USERNAME and GRAMPS_PASSWORD", false, ExitAuthentication},
		{"password alone", "", environmentPassword, "GRAMPS_PASSWORD is set without GRAMPS_USERNAME; set both to sign in from the environment", false, ExitUsage},
		{"username alone", "assistant", "", "no login session, and GRAMPS_USERNAME is set without GRAMPS_PASSWORD; set both, run auth login or set GRAMPS_TOKEN", false, ExitAuthentication},
		// A saved login's server is never one to send the password to.
		{"no server", "assistant", environmentPassword, "set GRAMPS_URL or --url to sign in as assistant", true, ExitUsage},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := signInServer(t)
			setEnv(t, "GRAMPS_USERNAME", test.username)
			setEnv(t, "GRAMPS_PASSWORD", test.password)
			if test.noServer {
				setEnv(t, "GRAMPS_URL", "")
				personal := filepath.Join(testEnv(t).getenv("GRAMPS_CONFIG_DIR"), "config.json")
				if err := config.Save(personal, config.Config{URL: server.URL, Username: "alex", Tokens: gramps.Tokens{Access: "personal-access", Refresh: "personal-refresh"}}); err != nil {
					t.Fatal(err)
				}
			}
			out, diagnostics, err := execute(t, "", "--error-format", "json", "people", "list")
			if err == nil || err.Error() != test.message || ExitCode(err) != test.exit || strings.Contains(out+diagnostics, environmentPassword) {
				t.Fatal("refusal", err, diagnostics)
			}
			if saved := environmentSessions(t); len(saved) != 0 || (test.password == "" || test.noServer) && signIns(server) != 0 {
				t.Fatal("refused sign-in saved a session or signed in", saved)
			}
		})
	}
}

func TestEnvironmentSignInsKeepOneSessionPerUser(t *testing.T) {
	t.Parallel()
	server := signInServer(t)
	server.AddUser("reviewer", "reviewer-"+environmentPassword)
	for _, username := range []string{"assistant", "reviewer", "assistant", "reviewer"} {
		setEnv(t, "GRAMPS_USERNAME", username)
		setEnv(t, "GRAMPS_PASSWORD", strings.TrimPrefix(username+"-", "assistant-")+environmentPassword)
		if _, _, err := execute(t, "", "people", "list"); err != nil {
			t.Fatal(username, err)
		}
	}
	if signIns(server) != 2 || len(environmentSessions(t)) != 2 {
		t.Fatal("alternating users replaced each other's sign-in", signIns(server), environmentSessions(t))
	}
}

func TestConcurrentFirstUsesSignInOnce(t *testing.T) {
	t.Parallel()
	server := signInServer(t)
	const runs = 6
	var wg sync.WaitGroup
	failures := make(chan error, runs)
	for range runs {
		wg.Go(func() {
			if _, _, err := execute(t, "", "people", "list"); err != nil {
				failures <- err
			}
		})
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	if signIns(server) != 1 {
		t.Fatal("concurrent first uses signed in more than once", signIns(server))
	}
}

func TestServerVersionIsRecordedAtSignInAndRefresh(t *testing.T) {
	t.Parallel()
	server := signInServer(t)
	version := func(version string) {
		server.SetMetadata(resource.Object{"gramps_webapi": map[string]any{"version": version}})
	}
	// answer answers the next request matching pattern with status, then
	// leaves it to the fake again.
	answer := func(pattern string, status int) {
		server.Override(pattern, func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
			server.Override(pattern, nil)
			w.WriteHeader(status)
			testcheck.Check(t).Result(w.Write([]byte(`{"error":{"code":422,"message":"Unknown field"}}`)))
		})
	}
	reads := 0
	// run runs people list, which reads the version only when reads says so.
	run := func(read, warned bool, failure string) {
		t.Helper()
		_, diagnostics, err := execute(t, "", "people", "list")
		if read {
			reads++
		}
		got := 0
		for _, request := range server.Requests() {
			if request.Path == "/api/metadata/server/" {
				got++
			}
		}
		if got != reads || strings.Contains(diagnostics, "Warning: the server runs Gramps Web API") != warned || failure == "" && err != nil || failure != "" && (err == nil || !strings.Contains(err.Error(), failure)) {
			t.Fatal("server version handling", got, diagnostics, err)
		}
	}
	run(true, false, "")
	answer("GET /api/people/{$}", http.StatusUnprocessableEntity)
	run(false, false, "HTTP 422: Unknown field")
	version("3.27.0rc1")
	answer("GET /api/people/{$}", http.StatusUnauthorized)
	run(true, true, "")
	if session, err := config.Load(t.Context(), environmentSession(t)); err != nil || session.ServerVersion != "3.27.0rc1" {
		t.Fatal("refresh did not record the server version", session.ServerVersion, err)
	}
	answer("GET /api/people/{$}", http.StatusUnprocessableEntity)
	run(false, false, "HTTP 422: Unknown field (the server runs Gramps Web API 3.27.0rc1; grmps is verified against "+schema.OpenAPIVersion+")")
	answer("GET /api/people/{$}", http.StatusUnauthorized)
	answer("GET /api/metadata/server/{$}", http.StatusServiceUnavailable)
	run(true, false, "read server version")
	answer("GET /api/people/{$}", http.StatusUnauthorized)
	answer("GET /api/metadata/server/{$}", http.StatusNotFound)
	run(true, false, "the server runs Gramps Web API before 3.23")
	version("3.23.1")
	answer("GET /api/people/{$}", http.StatusUnauthorized)
	run(true, false, "the server runs Gramps Web API 3.23.1, older than "+schema.OpenAPIVersion)

	for _, test := range []struct {
		name    string
		change  func(*grampsfake.Server)
		message string
	}{
		{"older", func(server *grampsfake.Server) {
			server.SetMetadata(resource.Object{"gramps_webapi": map[string]any{"version": "3.23.1"}})
		}, "older than " + schema.OpenAPIVersion},
		{"before 3.23", func(server *grampsfake.Server) {
			server.Override("GET /api/metadata/server/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) { w.WriteHeader(http.StatusNotFound) })
		}, "the server runs Gramps Web API before 3.23"},
		{"version read forbidden", func(server *grampsfake.Server) {
			server.Override("GET /api/metadata/server/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) { w.WriteHeader(http.StatusForbidden) })
		}, "sign in as assistant: read server version"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := signInServer(t)
			test.change(server)
			_, _, err := execute(t, "", "people", "list")
			if err == nil || !strings.Contains(err.Error(), test.message) || len(environmentSessions(t)) != 0 {
				t.Fatal("sign-in was not refused", err)
			}
		})
	}
}

func TestTokenSessionReadsServerVersionOnceBeforeItsFirstRequest(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SetMetadata(resource.Object{"gramps_webapi": map[string]any{"version": "3.27.0"}})
	note := "the server runs Gramps Web API 3.27.0; grmps is verified against " + schema.OpenAPIVersion
	// Concurrent first uses, as grmps mcp's tool calls can be, read the
	// version once, before any other request, and warn once.
	const runs = 4
	var wg sync.WaitGroup
	results := make(chan string, runs)
	for range runs {
		wg.Go(func() {
			_, diagnostics, err := execute(t, "", append(base, "people", "list")...)
			results <- fmt.Sprint(diagnostics, err)
		})
	}
	wg.Wait()
	close(results)
	var reported strings.Builder
	for result := range results {
		reported.WriteString(result)
	}
	if calls := requestCalls(server.Requests()); fmt.Sprint(calls) != "[GET /api/metadata/server/"+strings.Repeat(" GET /api/people/", runs)+"]" || strings.Count(reported.String(), "Warning: "+note+".") != 1 || strings.Count(reported.String(), "<nil>") != runs {
		t.Fatal("token session did not read the server version first, once", calls, reported.String())
	}
	server.Override("GET /api/people/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		testcheck.Check(t).Result(w.Write([]byte(`{"error":{"code":422,"message":"Unknown field"}}`)))
	})
	_, diagnostics, err := execute(t, "", append(base, "people", "list")...)
	if calls := requestCalls(server.Requests()); err == nil || !strings.HasSuffix(err.Error(), "HTTP 422: Unknown field ("+note+")") || len(calls) != runs+2 || strings.Contains(diagnostics, "Warning:") {
		t.Fatal("a later command read the version again, warned again or lost the note", calls, diagnostics, err)
	}

	for _, test := range []struct {
		name    string
		change  func(*grampsfake.Server)
		message string
	}{
		{"older", func(server *grampsfake.Server) {
			server.SetMetadata(resource.Object{"gramps_webapi": map[string]any{"version": "3.23.1"}})
		}, "the server runs Gramps Web API 3.23.1, older than " + schema.OpenAPIVersion},
		{"before 3.23", func(server *grampsfake.Server) {
			server.Override("GET /api/metadata/server/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) { w.WriteHeader(http.StatusNotFound) })
		}, "the server runs Gramps Web API before 3.23"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server, base := recordServer(t)
			test.change(server)
			_, _, err := execute(t, "", append(base, "people", "list")...)
			if calls := requestCalls(server.Requests()); err == nil || !strings.Contains(err.Error(), test.message) || fmt.Sprint(calls) != "[GET /api/metadata/server/]" {
				t.Fatal("token session was not refused before its first request", calls, err)
			}
		})
	}
}
