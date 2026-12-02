package contract_test

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func TestNativeTokenSetupAndTreeSelection(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	tree := s.command(t, "", "api", "GET", "trees/-")
	user := s.command(t, "", "api", "GET", "users/-/")
	body, err := resource.Encode(*s.tokens)
	if err != nil {
		t.Fatal(err)
	}
	result := s.command(t, string(body), "auth", "import-token", "--token", "@-", "--username", user.Str("name"), "--tree", tree.Str("id"))
	if result["verified"] != true || result.Str("tree") != tree.Str("id") {
		t.Fatal("native token import did not bind tree", result)
	}
	selected := s.command(t, "", "auth", "tree", tree.Str("id"))
	if selected["verified"] != true {
		t.Fatal("native tree selection was not verified", selected)
	}
	status := s.command(t, "", "auth", "status", "--check")
	if status.Str("tree") != tree.Str("id") || status.Str("server_user") != user.Str("name") {
		t.Fatal("native session identity changed", status)
	}
	providers := s.command(t, "", "auth", "oidc", "providers")
	if providers["enabled"] != false || providers["cli_callback_supported"] != false {
		t.Fatal("native capability differs", providers)
	}
}

// TestNativeEnvironmentSignIn signs in with GRAMPS_USERNAME and
// GRAMPS_PASSWORD on first use, reuses the saved sign-in, and signs in again
// once the session file is removed.
func TestNativeEnvironmentSignIn(t *testing.T) {
	requireContract(t)
	server := startContainer(t, 4, false)
	password := rand.Text()
	// Only the temporary container receives this generated password via stdin.
	docker(t, password+"\n", 2*time.Minute, "exec", "--interactive", server.container, "sh", "-c",
		`IFS= read -r password; exec python3 -m gramps_webapi user add Assistant "$password" --role 1`)
	dir := t.TempDir()
	values := map[string]string{"GRAMPS_CONFIG_DIR": dir, "GRAMPS_URL": server.client.BaseURL(), "GRAMPS_USERNAME": "Assistant", "GRAMPS_PASSWORD": password}
	env := cli.ProcessEnvironment()
	env.ConfigDir, env.Getenv = dir, func(key string) string { return values[key] }
	assistant := session{base: []string{"--timeout", "30s"}, configDir: dir, env: env}
	path := func() string {
		t.Helper()
		paths, err := filepath.Glob(filepath.Join(dir, "environment-*.json"))
		if err != nil || len(paths) != 1 {
			t.Fatal("want one sign-in session", paths, err)
		}
		return paths[0]
	}
	saved := func() config.Config {
		t.Helper()
		data, err := os.ReadFile(path())
		if err != nil || strings.Contains(string(data), password) {
			t.Fatal("sign-in was not saved without its password", err)
		}
		cfg, err := config.Load(t.Context(), path())
		if err != nil || cfg.Username != "Assistant" || cfg.Tokens.Access == "" || cfg.Tokens.Refresh == "" || !gramps.SameMinor(cfg.ServerVersion, schema.OpenAPIVersion) {
			t.Fatal("sign-in saved an incomplete session", cfg.ServerVersion, err)
		}
		return cfg
	}
	// The native login endpoint permits one request per second per IP.
	time.Sleep(1100 * time.Millisecond)
	status := assistant.command(t, "", "auth", "status", "--check")
	if status.Str("credentials") != "GRAMPS_USERNAME and GRAMPS_PASSWORD" || status.Str("server_user") != "Assistant" {
		t.Fatal("first use did not sign in from the environment", status)
	}
	first := saved()
	assistant.run(t, "", "people", "list")
	if saved().Tokens.Refresh != first.Tokens.Refresh {
		t.Fatal("a second run signed in again instead of using the saved session")
	}
	if err := os.Remove(path()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	assistant.run(t, "", "people", "list")
	if saved().Tokens.Refresh == first.Tokens.Refresh {
		t.Fatal("a removed session was not replaced by a new sign-in")
	}
}
