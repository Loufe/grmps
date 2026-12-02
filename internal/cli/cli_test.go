package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNamedAccountsKeepLoginRefreshAndLogoutSeparate(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_CONFIG_DIR", t.TempDir())
	setEnv(t, "GRAMPS_TOKEN", "unrelated-shared-token")
	setEnv(t, "GRAMPS_USERNAME", "unrelated-shared-user")
	sharedPath := filepath.Join(t.TempDir(), "shared.json")
	setEnv(t, "GRAMPS_CONFIG", sharedPath)
	if err := config.Save(sharedPath, config.Config{URL: "https://shared.example", Tokens: gramps.Tokens{Access: "shared"}}); err != nil {
		t.Fatal(err)
	}
	var requests []string
	srv := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token/":
			var credentials map[string]string
			if err := json.NewDecoder(r.Body).Decode(&credentials); err != nil {
				t.Error(err)
			}
			user := credentials["username"]
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"access_token":%q,"refresh_token":%q}`, user+"-expired", user+"-refresh"))
		case "/api/token/refresh/":
			if r.Header.Get("Authorization") != "Bearer alice-refresh" {
				t.Errorf("wrong account used to refresh: %q", r.Header.Get("Authorization"))
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"alice-renewed"}`))
		default:
			token := r.Header.Get("Authorization")
			requests = append(requests, token)
			if token == "Bearer alice-expired" {
				w.WriteHeader(401)
				testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"expired"}`))
				return
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"ok":true}`))
		}
	}))
	defer srv.Close()
	for _, name := range []string{"alice", "bob"} {
		if _, _, err := execute(t, "test-password\n", "--account", name, "--url", srv.URL, "auth", "login", "--username", name, "--password", "@-"); err != nil {
			t.Fatal(err)
		}
	}
	bobPath, _ := accountPath(t, "bob")
	bobBefore, err := os.ReadFile(bobPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob"} {
		if _, _, err := execute(t, "", "--account", name, "status"); err != nil {
			t.Fatal(err)
		}
		out, _, err := execute(t, "", "--account", name, "auth", "status")
		if err != nil {
			t.Fatal(err)
		}
		var status map[string]string
		if err := json.Unmarshal([]byte(out), &status); err != nil || status["account"] != name || status["username"] != name || status["credentials"] != "saved session" {
			t.Fatalf("incorrect named session status: %s, %v", out, err)
		}
	}
	if strings.Join(requests, ",") != "Bearer alice-expired,Bearer alice-renewed,Bearer bob-expired" {
		t.Fatalf("accounts used the wrong tokens: %v", requests)
	}
	bobAfter, err := os.ReadFile(bobPath)
	if err != nil || !bytes.Equal(bobBefore, bobAfter) {
		t.Fatal("Alice refresh modified Bob's session")
	}
	if _, _, err := execute(t, "", "--account", "alice", "auth", "logout"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bobPath); err != nil {
		t.Fatal("Alice logout removed Bob's session")
	}
	cfg, err := config.Load(t.Context(), sharedPath)
	if err != nil || cfg.Tokens.Access != "shared" {
		t.Fatal("named accounts modified the shared session")
	}
}

func TestAccountSelectionPrecedence(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_CONFIG_DIR", t.TempDir())
	setEnv(t, "GRAMPS_ACCOUNT", "bob")
	for _, tc := range []struct {
		args    []string
		account string
	}{
		{nil, "bob"},
		{[]string{"--account", "alice"}, "alice"},
		{[]string{"--config", filepath.Join(t.TempDir(), "custom.json")}, ""},
	} {
		out, _, err := execute(t, "", append(tc.args, "auth", "status")...)
		var status map[string]any
		if err != nil || json.Unmarshal([]byte(out), &status) != nil || status["account"] != tc.account {
			t.Errorf("selected account = %s, %v; want %q", out, err, tc.account)
		}
	}
	_, _, err := execute(t, "", "--account", "alice", "--config", "/tmp/config.json", "auth", "status")
	if err == nil {
		t.Fatal("accepted conflicting --account and --config flags")
	}
	_, _, err = execute(t, "", "--account", "../bob", "auth", "status")
	if err == nil || !strings.Contains(err.Error(), "account name") {
		t.Fatalf("accepted invalid account: %v", err)
	}
}

func TestMissingSessionNamesAccount(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_CONFIG_DIR", t.TempDir())
	// A named account does not sign in with the environment's credentials.
	setEnv(t, "GRAMPS_USERNAME", "unrelated-shared-user")
	setEnv(t, "GRAMPS_PASSWORD", "unrelated-shared-password")
	_, _, err := execute(t, "", "--account", "bob", "--url", "http://127.0.0.1:1", "people", "list")
	if err == nil || err.Error() != `account "bob" has no login session; run auth login` {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestForbiddenPointsToRole(t *testing.T) {
	t.Parallel()
	err := explain(&gramps.APIError{StatusCode: 403, Method: "PUT", Path: "/api/people/x", Message: "Forbidden"})
	if !strings.Contains(err.Error(), "auth status --check") {
		t.Fatalf("no role hint: %v", err)
	}
	var apiErr *gramps.APIError
	if !errors.As(err, &apiErr) {
		t.Fatal("hint hides the API error")
	}
}

func execute(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, diagnostics bytes.Buffer
	err := Run(t.Context(), "test", args, Streams{In: strings.NewReader(stdin), Out: &out, Err: &diagnostics}, environment(t))
	return out.String(), diagnostics.String(), err
}

// executeText runs a command with text output and refuses what no text view
// prints: a quoted handle key, which means a JSON dump, and the section_status
// and date_native fields JSON adds.
func executeText(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	out, diagnostic, err := execute(t, stdin, append([]string{"--format", "text"}, args...)...)
	for _, native := range []string{`"handle"`, "section_status", "date_native"} {
		if strings.Contains(out, native) {
			t.Errorf("%v: native field or value %q in\n%s", args, native, out)
		}
	}
	return out, diagnostic, err
}

// commandText runs a command that must succeed through executeText and
// requires each fragment in its view.
func commandText(t *testing.T, base, args []string, fragments ...string) string {
	t.Helper()
	out, diagnostic, err := executeText(t, "", append(slices.Clone(base), args...)...)
	if err != nil {
		t.Fatalf("%v: %v\n%s\n%s", args, err, diagnostic, out)
	}
	for _, fragment := range fragments {
		if !strings.Contains(out, fragment) {
			t.Errorf("%v: missing %q in\n%s", args, fragment, out)
		}
	}
	return out
}

func TestRecordCommandsAndSearch(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "external-token")
	var path string
	var query url.Values
	srv := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		path, query = r.URL.Path, r.URL.Query()
		if r.Header.Get("Authorization") != "Bearer external-token" {
			t.Error("missing token")
		}
		switch query.Get("gramps_id") {
		case "I0001":
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"gramps_id":"I0001","handle":"abc"}]`))
			return
		case "source-handle":
			testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"abc","large_number":9007199254740993}]`))
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "missing.json")}
	out, _, err := execute(t, "", append(base, "people", "list", "--result", "record", "--page", "2", "--page-size", "5", "-q", "sort=surname,gramps_id")...)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/api/people/" || query.Get("page") != "2" || query.Get("pagesize") != "5" || query.Get("sort") != "surname,gramps_id" {
		t.Fatalf("incorrect list request: %s %v", path, query)
	}
	if !strings.Contains(out, "9007199254740993") {
		t.Fatalf("lost numeric precision: %s", out)
	}
	out, _, err = execute(t, "", append(base, "people", "get", "I0001", "--profile", "all")...)
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("gramps_id") != "I0001" || query.Get("profile") != "all" || out != "{\"gramps_id\":\"I0001\",\"handle\":\"abc\"}\n" {
		t.Fatalf("incorrect ID lookup: %v %s", query, out)
	}
	_, _, err = execute(t, "", append(base, "sources", "get", "source-handle", "--extend", "all")...)
	if err != nil || path != "/api/sources/source-handle" || query.Get("extend") != "all" {
		t.Fatalf("incorrect handle lookup: %v %s %v", err, path, query)
	}
	_, _, err = execute(t, "", append(base, "search", "José", "&", "Mary", "--type", "person,family")...)
	if err != nil || path != "/api/search/" || query.Get("query") != "José & Mary" || query.Get("type") != "person,family" {
		t.Fatalf("incorrect search: %v %s %v", err, path, query)
	}
}

func TestLoginPersistsAndStatusDoesNotPrintTokens(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	srv := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/token/" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"private-access","refresh_token":"private-refresh"}`))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	out, diagnostics, err := execute(t, "secret\n", "--config", path, "--url", srv.URL, "auth", "login", "--username", "owner", "--password", "@-")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out+diagnostics, "private-") || strings.Contains(out+diagnostics, "secret") {
		t.Fatal("login exposed credentials")
	}
	cfg, err := config.Load(t.Context(), path)
	if err != nil || cfg.Tokens.Access != "private-access" || cfg.Tokens.Refresh != "private-refresh" || cfg.Username != "owner" {
		t.Fatalf("incorrect saved session: %v", err)
	}
	out, _, err = execute(t, "", "--config", path, "auth", "status")
	if err != nil || !strings.Contains(out, "saved session") || strings.Contains(out, "private-") {
		t.Fatalf("incorrect auth status: %s %v", out, err)
	}
}

func TestSessionCannotBeSentToAnotherServer(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(path, config.Config{URL: "https://original.example/api/", Tokens: gramps.Tokens{Access: "secret", Refresh: "refresh"}}); err != nil {
		t.Fatal(err)
	}
	_, _, err := execute(t, "", "--config", path, "--url", "https://different.example", "people", "list")
	if err == nil || !strings.Contains(err.Error(), "different server") {
		t.Fatalf("expected server mismatch, got %v", err)
	}
}

func TestGenericAPI(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	var method, body, authorization string
	srv := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		method, authorization = r.Method, r.Header.Get("Authorization")
		var buffer bytes.Buffer
		testcheck.Check(t).Result(buffer.ReadFrom(r.Body))
		body = buffer.String()
		testcheck.Check(t).Result(fmt.Fprint(w, `{"ok":true}`))
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "missing.json")}
	out, _, err := execute(t, "", append(base, "api", "GET", "openapi.json", "--no-auth", "--result", "record")...)
	if err != nil || method != "GET" || authorization != "" || strings.TrimSpace(out) != `{"ok":true}` {
		t.Fatalf("incorrect public request: %v %s", err, out)
	}
	setEnv(t, "GRAMPS_TOKEN", "token")
	_, _, err = execute(t, `{"primary_name":{"first_name":"Test"}}`, append(base, "api", "POST", "people/", "--data", "@-")...)
	if err != nil || method != "POST" || authorization != "Bearer token" || body != `{"primary_name":{"first_name":"Test"}}` {
		t.Fatalf("incorrect write request: %v %s", err, body)
	}
	_, _, err = execute(t, "invalid", append(base, "api", "POST", "people/", "--data", "@-")...)
	if err == nil || !strings.Contains(err.Error(), "valid JSON") {
		t.Fatalf("expected JSON validation, got %v", err)
	}
}

func TestRefreshPersistsAcrossCLIInvocations(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	refreshes := 0
	srv := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token/refresh/" {
			refreshes++
			testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"renewed"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer renewed" {
			w.WriteHeader(401)
			testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"expired"}`))
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Test"}`))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(path, config.Config{URL: srv.URL, Tokens: gramps.Tokens{Access: "expired", Refresh: "refresh"}}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, _, err := execute(t, "", "--config", path, "status"); err != nil {
			t.Fatal(err)
		}
	}
	if refreshes != 1 {
		t.Fatalf("session was not persisted: refreshes=%d", refreshes)
	}
	cfg, err := config.Load(t.Context(), path)
	if err != nil || cfg.Tokens != (gramps.Tokens{Access: "renewed", Refresh: "refresh"}) {
		t.Fatalf("incorrect persisted tokens: %v", err)
	}
}

func TestNamedAccountStatusBeforeLogin(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_CONFIG_DIR", t.TempDir())
	path, err := accountPath(t, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Save(path, config.Config{URL: "http://example.invalid/api/", Username: "alice"}); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "", "--account", "alice", "auth", "status")
	if err != nil {
		t.Fatal(err)
	}
	var status map[string]string
	if err := json.Unmarshal([]byte(out), &status); err != nil {
		t.Fatal(err)
	}
	if status["username"] != "alice" || status["credentials"] != "none" {
		t.Fatalf("incorrect configured account status: %s", out)
	}
}

func TestCLIRequestsUseSuppliedVersion(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	const version = "v1.2.3-4-gabcdef"
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != "grmps/"+version {
			t.Errorf("User-Agent = %q; want grmps/%s", got, version)
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	}))
	defer server.Close()
	var out, diagnostics bytes.Buffer
	err := Run(t.Context(), version, []string{"--url", server.URL, "api", "GET", "metadata/", "--no-auth"}, Streams{Out: &out, Err: &diagnostics}, environment(t))
	if err != nil {
		t.Fatal(err, diagnostics.String())
	}
}
