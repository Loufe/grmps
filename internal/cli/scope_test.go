package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/spf13/cobra"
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
		{[]string{"--save", saved, "people", "get", "I0001"}, "--save names a local file"},
		{[]string{"--config", refs, "people", "get", "I0001"}, "--config cannot be set here"},
		{[]string{"--url", server.URL, "people", "get", "I0001"}, "--url cannot be set here"},
		{[]string{"--account", "other", "people", "get", "I0001"}, "--account cannot be set here"},
		{[]string{"--max-record-changes", "0", "notes", "create", "--text", "Synthetic note"}, "--max-record-changes cannot be set here"},
		{[]string{"people", "review", "I0001", "--accepted", refs}, "--accepted names a local file"},
		{[]string{"media", "download", "O0001", "--output", saved}, "--output names a local file"},
		{[]string{"media", "upload", refs}, "requires access to local files"},
		{[]string{"receipt", "show", refs}, "requires access to local files"},
		{[]string{"bookmarks", "export", "--output", saved}, "requires access to local files"},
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

// scopeFolder is a folder for a remote run, with its links resolved, beside
// a file outside it that no run may reach.
func scopeFolder(t *testing.T) (folder, outside string) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder, outside = filepath.Join(parent, "folder"), filepath.Join(parent, "outside.txt")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		outside:                             "I0001\n",
		filepath.Join(folder, "refs.txt"):   "I0001\n",
		filepath.Join(folder, "family.ged"): "0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @I1@ INDI\n1 NAME Alex /Example/\n0 TRLR\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return folder, outside
}

func TestScopeFolderHoldsEveryPathARemoteRunNames(t *testing.T) {
	t.Parallel()
	server := scopedServer(t)
	server.Seed(t, "media", resource.Object{"handle": "m1", "gramps_id": "O0001", "mime": "image/jpeg"})
	server.SeedFile(t, "m1", []byte("synthetic image bytes"))
	folder, outside := scopeFolder(t)
	writes := Scope{Remote: true, Folder: folder, Writes: OrdinaryWrites}
	reads := Scope{Remote: true, Folder: folder, Writes: NoWrites}
	// Relative paths start in the folder, and a path inside it may be absolute.
	for _, tc := range []struct {
		scope Scope
		args  []string
		want  string
	}{
		{reads, []string{"people", "get", "@refs.txt"}, `"gramps_id":"I0001"`},
		{reads, []string{"people", "get", "@" + filepath.Join(folder, "refs.txt")}, `"gramps_id":"I0001"`},
		{reads, []string{"collection", "people", "family.ged"}, "Alex"},
		{writes, []string{"media", "download", "O0001", "--output", "original.jpg"}, ""},
	} {
		out, _, err := executeScoped(t, tc.scope, "", tc.args...)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Errorf("%v: %q, %v", tc.args, out, err)
		}
	}
	out, _, err := executeScoped(t, writes, "", "--save", "saved.json", "people", "get", "I0001")
	var receipt saveReceipt
	if err != nil || jsoninput.Decode([]byte(out), &receipt) != nil || receipt.Saved != filepath.Join(folder, "saved.json") {
		t.Errorf("--save receipt: %q, %v", out, err)
	}
	if data, err := os.ReadFile(filepath.Join(folder, "saved.json")); err != nil || !strings.Contains(string(data), `"gramps_id":"I0001"`) {
		t.Errorf("--save in the folder: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(folder, "original.jpg")); err != nil || string(data) != "synthetic image bytes" {
		t.Errorf("--output in the folder: %q, %v", data, err)
	}
	for _, tc := range []struct {
		scope Scope
		args  []string
		want  string
	}{
		{reads, []string{"people", "get", "@" + outside}, "@FILE must be inside the folder"},
		{reads, []string{"people", "get", "@../outside.txt"}, "@FILE must be inside the folder"},
		{reads, []string{"collection", "people", outside}, "must be inside the folder"},
		{writes, []string{"--save", "../saved.json", "people", "get", "I0001"}, "--save must be inside the folder"},
		{writes, []string{"media", "download", "O0001", "--output", outside}, "--output must be inside the folder"},
		{writes, []string{"media", "replace", "O0001", "refs.txt", "--missing", "--backup", "."}, "--backup names the folder set for grmps itself"},
		{reads, []string{"people", "review", "I0001", "--accepted", ""}, "--accepted names no path"},
		{reads, []string{"--save", "read.json", "people", "get", "I0001"}, "--save saves a local file, and this run only reads"},
		{reads, []string{"backup", "media", "mirror"}, "saves a local file, and this run only reads"},
		{writes, []string{"backup", "media", "mirror", "--prune"}, "--prune cannot be set here"},
		{writes, []string{"--config", "refs.txt", "people", "get", "I0001"}, "--config cannot be set here"},
		{writes, []string{"media", "import-archive", "media.zip"}, `unknown command "import-archive"`},
	} {
		out, _, err := executeScoped(t, tc.scope, "", tc.args...)
		if err == nil || out != "" || !strings.Contains(err.Error(), tc.want) || ExitCode(err) != ExitUsage {
			t.Errorf("%v: %q, %v", tc.args, out, err)
		}
	}
	for _, unwritten := range []string{"read.json", "mirror", filepath.Join("..", "saved.json"), filepath.Join("..", "folder.json")} {
		if _, err := os.Lstat(filepath.Join(folder, unwritten)); !os.IsNotExist(err) {
			t.Errorf("a refused run wrote %s: %v", unwritten, err)
		}
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "I0001\n" {
		t.Errorf("the file outside the folder changed: %q, %v", data, err)
	}
}

// A command reaches localFile only through Run, which always sets a scope.
func TestLocalFileReadsNothingOutsideARun(t *testing.T) {
	t.Parallel()
	if path, err := localFile(t.Context(), "refs.txt"); err == nil {
		t.Fatalf("a context without a scope named %q", path)
	}
}

func TestPathArgumentRefusesASecondPosition(t *testing.T) {
	t.Parallel()
	cmd := pathArgument(&cobra.Command{Use: "synthetic"}, 0, completeFile)
	defer func() {
		if recover() == nil {
			t.Fatal("a second path argument was accepted")
		}
	}()
	pathArgument(cmd, 1, completeFile)
}

func TestScopeFolderRefusesLinksThatLeaveIt(t *testing.T) {
	t.Parallel()
	scopedServer(t)
	folder, outside := scopeFolder(t)
	if err := os.Symlink(outside, filepath.Join(folder, "link.txt")); err != nil {
		t.Skip("links cannot be created here:", err)
	}
	for name, target := range map[string]string{"away": filepath.Dir(outside), "dangling.json": filepath.Join(filepath.Dir(outside), "new.json")} {
		if err := os.Symlink(target, filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	scope := Scope{Remote: true, Folder: folder, Writes: OrdinaryWrites}
	for _, args := range [][]string{
		{"people", "get", "@link.txt"},
		{"people", "get", "@away/outside.txt"},
		{"--save", "away/saved.json", "people", "get", "I0001"},
		{"--save", "dangling.json", "people", "get", "I0001"},
	} {
		if out, _, err := executeScoped(t, scope, "", args...); err == nil || out != "" {
			t.Errorf("%v followed a link out of the folder: %q", args, out)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(outside))
	if err != nil || len(entries) != 2 {
		t.Errorf("a run wrote outside the folder: %v, %v", entries, err)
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
