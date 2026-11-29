package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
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
