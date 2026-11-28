package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

// executeScoped runs a command line as execute does, under scope.
func executeScoped(t *testing.T, scope Scope, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, diagnostics bytes.Buffer
	env := environment(t)
	env.Scope = scope
	err := Run(t.Context(), "test", args, Streams{In: strings.NewReader(stdin), Out: &out, Err: &diagnostics}, env)
	return out.String(), diagnostics.String(), err
}

// scopedServer is a fake tree reached through the environment, as a remote
// run must reach it, holding person I0001.
func scopedServer(t *testing.T) *grampsfake.Server {
	t.Helper()
	server, _ := recordServer(t)
	setEnv(t, "GRAMPS_URL", server.URL)
	server.Seed(t, "people", resource.Object{"handle": "p1", "gramps_id": "I0001"})
	return server
}

func TestScopeWritesRefuseBeforeAnyChange(t *testing.T) {
	t.Parallel()
	server := scopedServer(t)
	for _, tc := range []struct {
		writes WriteScope
		args   []string
		want   string
	}{
		{NoWrites, []string{"notes", "create", "--text", "Synthetic note"}, "this run only reads"},
		{NoWrites, []string{"notes", "create", "--text", "Synthetic note", "--dry-run"}, "this run only reads"},
		{OrdinaryWrites, []string{"people", "delete", "I0001"}, "needs review"},
		{OrdinaryWrites, []string{"people", "delete", "I0001", "--dry-run"}, "needs review"},
		{OrdinaryWrites, []string{"people", "delete", "I0001", "--expect", strings.Repeat("0", 64)}, "needs review"},
	} {
		_, _, err := executeScoped(t, Scope{Writes: tc.writes}, "", tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) || ExitCode(err) != ExitUsage {
			t.Errorf("%v under %d: %v", tc.args, tc.writes, err)
		}
	}
	if writes := mutations(server.Requests()); len(writes) != 0 {
		t.Fatalf("refused writes reached the server: %v", requestCalls(writes))
	}
	out, _, err := executeScoped(t, Scope{Writes: OrdinaryWrites}, "", "notes", "create", "--text", "Synthetic note")
	if err != nil || !strings.Contains(out, `"outcome":"created"`) {
		t.Fatalf("ordinary write refused: %s, %v", out, err)
	}
}

func TestScopeCommandsRemoveUnlistedCommands(t *testing.T) {
	t.Parallel()
	scopedServer(t)
	scope := Scope{Commands: []string{"people", "status"}}
	help, _, err := executeScoped(t, scope, "", "--help")
	if err != nil || !strings.Contains(help, "\n  people ") || !strings.Contains(help, "\n  grmps writes ") || !strings.Contains(help, "\n  help ") {
		t.Fatalf("listed commands, topics or help missing: %s, %v", help, err)
	}
	for _, unlisted := range []string{"api", "completion", "notes", "auth"} {
		if strings.Contains(help, "\n  "+unlisted+" ") {
			t.Errorf("help lists %s", unlisted)
		}
	}
	for _, args := range [][]string{{"api", "GET", "metadata/"}, {"completion", "bash"}, {"help", "api"}, {"__complete", "people", ""}, {"__completeNoDesc", "notes", "create", "--text", "@"}} {
		out, _, err := executeScoped(t, scope, "", args...)
		if err == nil || out != "" || !strings.Contains(err.Error(), "unknown command") || ExitCode(err) != ExitUsage {
			t.Errorf("%v reachable: %q, %v", args, out, err)
		}
	}
	if out, _, err := executeScoped(t, scope, "", "--error-format", "json", "people", "get", "I0001"); err != nil || !strings.Contains(out, `"gramps_id":"I0001"`) {
		t.Fatalf("listed command refused: %s, %v", out, err)
	}
	if out, _, err := executeScoped(t, scope, "", "help", "writes"); err != nil || out == "" {
		t.Fatalf("help topic refused: %v", err)
	}
}

func TestScopeRemoteNamesNoLocalFile(t *testing.T) {
	t.Parallel()
	server := scopedServer(t)
	server.Seed(t, "media", resource.Object{"handle": "m1", "gramps_id": "O0001", "mime": "image/jpeg"})
	server.SeedFile(t, "m1", []byte("synthetic image bytes"))
	directory := t.TempDir()
	refs := filepath.Join(directory, "refs.txt")
	if err := os.WriteFile(refs, []byte("I0001\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(directory, "saved.json")
	remote := Scope{Remote: true}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"people", "get", "@" + refs}, "@FILE names a local file"},
		{[]string{"anniversaries", "export", "--token", "@" + refs, "--output", "-"}, "@FILE names a local file"},
		{[]string{"--save", saved, "people", "get", "I0001"}, "--save cannot be set here"},
		{[]string{"--config", refs, "people", "get", "I0001"}, "--config cannot be set here"},
		{[]string{"--url", server.URL, "people", "get", "I0001"}, "--url cannot be set here"},
		{[]string{"--account", "other", "people", "get", "I0001"}, "--account cannot be set here"},
		{[]string{"--max-record-changes", "0", "notes", "create", "--text", "Synthetic note"}, "--max-record-changes cannot be set here"},
		{[]string{"people", "review", "I0001", "--accepted", refs}, "--accepted cannot be set here"},
		{[]string{"media", "download", "O0001", "--output", saved}, "--output cannot be set here"},
		{[]string{"media", "upload", refs}, `unknown command "upload"`},
		{[]string{"receipt", "show", refs}, `unknown command "receipt"`},
		{[]string{"bookmarks", "export", "--output", saved}, `unknown command "export"`},
	} {
		out, _, err := executeScoped(t, remote, "", tc.args...)
		if err == nil || out != "" || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %q, %v", tc.args, out, err)
		}
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatalf("a refused run wrote a local file: %v", err)
	}
	if out, _, err := executeScoped(t, remote, "I0001\n", "people", "get", "@-"); err != nil || !strings.Contains(out, `"gramps_id":"I0001"`) {
		t.Fatalf("@- refused: %s, %v", out, err)
	}
	if out, _, err := executeScoped(t, remote, "", "media", "download", "O0001", "--output", "-"); err != nil || out != "synthetic image bytes" {
		t.Fatalf("--output - refused: %q, %v", out, err)
	}
	if out, _, err := executeScoped(t, Scope{}, "", "media", "--help"); err != nil || !strings.Contains(out, "\n  upload ") {
		t.Fatalf("terminal lost media upload: %v", err)
	}
}

func TestScopeRemoteHelpAndUsageErrors(t *testing.T) {
	t.Parallel()
	scopedServer(t)
	remote := Scope{Remote: true}
	help, _, err := executeScoped(t, remote, "", "people", "get", "--help")
	if err != nil || !strings.Contains(help, "--profile") || strings.Contains(help, "Global Flags") || strings.Contains(help, "--jq") {
		t.Fatalf("remote help kept global flags or lost local ones: %s, %v", help, err)
	}
	_, diagnostics, err := executeScoped(t, remote, "", "people", "get")
	if err == nil || ExitCode(err) != ExitUsage || !strings.Contains(diagnostics, "missing ID|HANDLE|@FILE argument") || !strings.Contains(diagnostics, "Usage:\n  grmps people get") || strings.Contains(diagnostics, "Global Flags") {
		t.Fatalf("usage error lacks brief usage: %s, %v", diagnostics, err)
	}
	_, diagnostics, err = executeScoped(t, remote, "", "--error-format", "json", "people", "get")
	if err == nil || !strings.Contains(diagnostics, `"code":"invalid_input"`) || !strings.Contains(diagnostics, `Usage:\n  grmps people get`) {
		t.Fatalf("JSON usage error lacks usage: %s, %v", diagnostics, err)
	}
	if _, diagnostics, err = executeScoped(t, Scope{}, "", "people", "get"); err == nil || strings.Contains(diagnostics, "Usage:") {
		t.Fatalf("terminal usage error changed: %s, %v", diagnostics, err)
	}
	// A refusal is not a malformed command line, so it carries no usage.
	if _, diagnostics, err = executeScoped(t, remote, "", "--save", "saved.json", "people", "get", "I0001"); ExitCode(err) != ExitUsage || strings.Contains(diagnostics, "Usage:") {
		t.Fatalf("refusal carries usage: %s, %v", diagnostics, err)
	}
}
