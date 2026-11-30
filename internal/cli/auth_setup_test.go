package cli

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/lock"
)

func setupJWT(tree string) string {
	return "header." + base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"tree":%q}`, tree)) + ".SECRET_SIGNATURE"
}

func TestTokenImportVerifiedTreeAccountAndSecretHandling(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	token := setupJWT("tree-one")
	wrong := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wrong {
			w.WriteHeader(403)
			testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"SECRET_SIGNATURE echoed-secret"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("incorrect token")
		}
		if serveServerVersion(t, w, r) {
			return
		}
		switch r.URL.Path {
		case "/api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","role":4}`))
		case "/api/trees/-":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"id":"tree-one"}`))
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	base := []string{"--account", "alice", "--url", server.URL}
	args := append(slices.Clone(base), "auth", "import-token", "--token", "@-", "--kind", "jwt", "--username", "Alice", "--tree", "tree-one")
	out, diag, err := execute(t, token, args...)
	if err != nil || !strings.Contains(out, `"verified":true`) || strings.Contains(out+diag, "SECRET_SIGNATURE") {
		t.Fatal("token setup failed or leaked", err, out, diag)
	}
	path, _ := accountPath(t, "alice")
	cfg, err := config.Load(t.Context(), path)
	if err != nil || cfg.Tree != "tree-one" || cfg.Username != "Alice" || cfg.Tokens.Access != token {
		t.Fatal("incorrect isolated session", err)
	}
	before, _ := os.ReadFile(path)
	_, _, err = execute(t, token, append(slices.Clone(base), "auth", "import-token", "--token", "@-", "--kind", "jwt", "--tree", "other")...)
	if err == nil {
		t.Fatal("wrong selection accepted")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("failed verification replaced session")
	}
	wrong = true
	out, diag, err = execute(t, token, args...)
	if err == nil || strings.Contains(out+diag+err.Error(), "SECRET_SIGNATURE") {
		t.Fatal("server echo leaked credentials")
	}
	_, _, err = execute(t, `{"access_token": "LEAK_ME"`, append(slices.Clone(base), "auth", "import-token", "--token", "@-")...)
	if err == nil || strings.Contains(err.Error(), "LEAK_ME") {
		t.Fatal("invalid JSON leaked credentials")
	}
	for _, args := range [][]string{{"auth", "import-token", "--token", "LEAK_ME"}, {"server-settings", "set", "EMAIL_HOST_PASSWORD", "--value", "LEAK_ME", "--dry-run"}, {"users", "create", "alex", "--password", "LEAK_ME", "--dry-run"}} {
		if _, _, err := execute(t, "", append(slices.Clone(base), args...)...); err == nil || strings.Contains(err.Error(), "LEAK_ME") || !strings.Contains(err.Error(), "@FILE or @-") {
			t.Fatal("literal secret accepted or echoed", args, err)
		}
	}
}

func TestOIDCDoesNotPretendBrowserHandoffIsSupported(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	exchanges := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/oidc/config/" {
			exchanges++
			t.Error("unexpected exchange")
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"enabled":true,"providers":[{"id":"native","name":"Native","login_url":"https://public.example.org/api/oidc/login/?provider=native"}]}`))
	}))
	defer server.Close()
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "session.json"), "auth", "oidc", "login"}
	out, _, err := execute(t, "", base...)
	if err != nil || !strings.Contains(out, `"cli_callback_supported":false`) || !strings.Contains(out, "provider=native") || exchanges != 0 {
		t.Fatal("incorrect native login discovery", err, out)
	}
}

func TestLoginTreeRequiresMatchingTokenClaim(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	token := setupJWT("tree-two")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		switch r.URL.Path {
		case "/api/token/":
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"refresh"}`, token))
		case "/api/trees/-":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"id":"tree-one"}`))
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer server.Close()
	_, _, err := execute(t, "secret\n", "--account", "alice", "--url", server.URL, "auth", "login", "--username", "Alice", "--password", "@-", "--tree", "tree-one")
	if err == nil || !strings.Contains(err.Error(), "token tree claim") {
		t.Fatal("login accepted a token claiming another tree", err)
	}
	path, _ := accountPath(t, "alice")
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatal("mismatched login saved a session", statErr)
	}
}

// The synctest bubble uses http.DefaultTransport, whose idle connections any
// parallel httptest.Server.Close would close from outside the bubble, so this
// test must not run in parallel.
func TestTreeSelectionReloadsSessionAfterWaiting(t *testing.T) {
	cleanEnvironment(t)
	for _, change := range []string{"login", "refresh", "logout"} {
		t.Run(change, func(t *testing.T) {
			authorization := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				authorization <- r.Header.Get("Authorization")
				testcheck.Check(t).Result(fmt.Fprint(w, `{"id":"tree-one"}`))
			}))
			defer server.Close()
			path := filepath.Join(t.TempDir(), "session.json")
			initial := config.Config{URL: server.URL + "/api/", Username: "old-user", Tree: "tree-one", Tokens: gramps.Tokens{Access: setupJWT("tree-one"), Refresh: "old-refresh"}}
			if err := config.Save(path, initial); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				defer http.DefaultTransport.(*http.Transport).CloseIdleConnections()
				release, err := lock.Session(t.Context(), path+".session.lock", 0, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { release() }()
				done := make(chan error, 1)
				go func() {
					_, _, err := execute(t, "", "--config", path, "--url", server.URL, "auth", "tree", "tree-one")
					done <- err
				}()
				// The command is now waiting for the session lock, after any pre-lock reads.
				synctest.Wait()
				current := initial
				access := strings.Replace(setupJWT("tree-one"), "SECRET_SIGNATURE", "NEW_SIGNATURE", 1)
				current.Tokens = gramps.Tokens{Access: access, Refresh: "new-refresh"}
				if change == "login" {
					current.Username = "new-user"
				}
				if change == "logout" {
					err = config.Remove(path)
				} else {
					err = config.Save(path, current)
				}
				if err != nil {
					t.Fatal(err)
				}
				release()
				release = func() {}
				err = <-done
				if change == "logout" {
					if err == nil {
						t.Fatal("tree selection accepted a removed session")
					}
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatal("tree selection recreated a removed session", err)
					}
					select {
					case <-authorization:
						t.Fatal("tree selection dispatched with removed credentials")
					default:
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if got := <-authorization; got != "Bearer "+access {
					t.Fatal("tree selection verified superseded credentials")
				}
				saved, err := config.Load(t.Context(), path)
				if err != nil || saved != current {
					t.Fatal("tree selection replaced the current session", err)
				}
			})
		})
	}
}
