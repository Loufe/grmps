package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/research"
	"github.com/Loufe/grmps/internal/testutil/clibinary"
	"github.com/spf13/cobra"
)

// Exercise Cobra's actual hidden command through the public Run entry point.
// A reachable server catches accidental live discovery, while a missing named
// session ensures completions do not require any authentication setup.
func offlineCompleter(t *testing.T) func(*testing.T, ...string) ([]string, cobra.ShellCompDirective) {
	t.Helper()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_ACCOUNT", "alice")
	setEnv(t, "GRAMPS_ACCOUNT_LOCKED", "1")
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		if count := requests.Load(); count != 0 {
			t.Errorf("offline completion made %d HTTP requests", count)
		}
	})
	setEnv(t, "GRAMPS_URL", server.URL)
	return func(t *testing.T, args ...string) ([]string, cobra.ShellCompDirective) {
		t.Helper()
		// Cobra can return :0 after reporting an invalid test command directly to
		// process stderr. Validate flag spelling so that cannot pass a path test;
		// partial values are not valid choices yet, so check only flag names.
		command, remaining, err := New("test").Find(args)
		if err != nil {
			t.Fatalf("invalid completion command %q: %v", args, err)
		}
		for _, arg := range remaining {
			name, _, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
			if strings.HasPrefix(arg, "--") && command.Flags().Lookup(name) == nil {
				t.Fatalf("invalid completion flag %q in %q", arg, args)
			}
		}
		out, diagnostics, err := execute(t, "", append([]string{"__complete"}, args...)...)
		if err != nil {
			t.Fatalf("completion %q: %v\n%s", args, err, diagnostics)
		}
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		last := lines[len(lines)-1]
		if !strings.HasPrefix(last, ":") {
			t.Fatalf("missing Cobra directive: %q", out)
		}
		directive, err := strconv.Atoi(last[1:])
		if err != nil {
			t.Fatal(err)
		}
		choices := []string{}
		for _, line := range lines[:len(lines)-1] {
			choice, _, _ := strings.Cut(line, "\t")
			choices = append(choices, choice)
		}
		if strings.Contains(diagnostics, "login") || requests.Load() != 0 {
			t.Fatalf("completion used authentication or HTTP: %s", diagnostics)
		}
		return choices, cobra.ShellCompDirective(directive)
	}
}

func TestOfflineEnumCompletion(t *testing.T) {
	t.Parallel()
	complete := offlineCompleter(t)
	for _, test := range []struct {
		args, want []string
	}{
		{[]string{"--result", ""}, []string{"summary", "diff", "record"}},
		{[]string{"people", "get", "I1", "--result", "r"}, []string{"record"}},
		{[]string{"--format", "t"}, []string{"text"}},
		{[]string{"--error-format", "j"}, []string{"json"}},
		{[]string{"metadata", "--format", "t"}, []string{"text"}},
		{[]string{"--result", "bad"}, []string{}},
		{[]string{"people", "create", "--gender", ""}, []string{"female", "male", "unknown", "other"}},
		{[]string{"people", "edit", "I1", "--gender=o"}, []string{"other"}},
		{[]string{"people", "show", "I1", "--evidence", ""}, research.EvidenceLevels()},
		{[]string{"tasks", "list", "--status", "In"}, []string{"In Progress"}},
		{[]string{"tasks", "edit", "S1", "--status", ""}, resource.TaskStatuses()},
		{[]string{"tasks", "create", "title", "--priority", ""}, resource.TaskPriorities()},
		{[]string{"tasks", "list", "--priority", "l"}, []string{"low"}},
		// Earlier enum values are parsed, and validated, before completing.
		{[]string{"tasks", "list", "--status", "Open", "--priority", "h"}, []string{"high"}},
		{[]string{"tasks", "list", "--status=open", "--status", "B"}, []string{"Blocked"}},
		{[]string{"--format", "JSON", "people", "get", "I1", "--result", "r"}, []string{"record"}},
		{[]string{"people", "show", "I1", "--evidence", "none", "--sections", "events,n"}, []string{"events,names", "events,notes"}},
		{[]string{"types", "list", "--kind", "c"}, []string{"custom"}},
		{[]string{"auth", "import-token", "--kind", "j"}, []string{"json", "jwt"}},
		{[]string{"filters", "create", "people", "name", "--function", "o"}, []string{"or", "one"}},
		{[]string{"people", "clear-primary", "I1", "--primary", "b"}, []string{"birth", "both"}},
		{[]string{"events", "attach", "E1", "--primary", "b"}, []string{"birth"}},
		{[]string{"tree", "verify", "--severity", "w"}, []string{"warning"}},
		{[]string{"tree", "verify", "--fail-on", "a"}, []string{"any"}},
		{[]string{"tree", "verify", "--type", "f"}, []string{"family"}},
		{[]string{"media", "ocr", "run", "O1", "--ocr-format", "h"}, []string{"hocr"}},
		{[]string{"collection", "show", "source.rmtree", "person:1", "--sections", "events,f"}, []string{"events,families"}},
		{[]string{"places", "timeline", "P1", "--event-classes", "religious,t"}, []string{"religious,travel"}},
		{[]string{"schema", "pe"}, []string{"people"}},
		{[]string{"query-schema", "ev"}, []string{"events"}},
		{[]string{"filters", "rules", "tag"}, []string{}},
		{[]string{"bookmarks", "get", "tag"}, []string{}},
		{[]string{"bookmarks", "delete", "pe"}, []string{"people"}},
		{[]string{"bookmarks", "delete", "tag"}, []string{}},
		{[]string{"api", "P"}, []string{"POST", "PUT", "PATCH"}},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			choices, directive := complete(t, test.args...)
			if !slices.Equal(choices, test.want) || directive != cobra.ShellCompDirectiveNoFileComp {
				t.Fatalf("got %q (%v), want %q (NoFileComp)", choices, directive, test.want)
			}
		})
	}
	for _, kind := range resource.Types {
		sections := research.Sections(kind)
		if len(sections) == 0 {
			continue
		}
		t.Run(kind.Name+" show sections", func(t *testing.T) {
			choices, directive := complete(t, kind.Name, "show", "ID", "--sections", "")
			if !slices.Equal(choices, sections) || directive != cobra.ShellCompDirectiveNoFileComp {
				t.Fatalf("got %q (%v), want %q", choices, directive, sections)
			}
		})
	}
	choices, _ := complete(t, "people", "show", "I1", "--sections", "events,f")
	if !slices.Equal(choices, []string{"events,families"}) {
		t.Fatal(choices)
	}
	choices, _ = complete(t, "people", "show", "I1", "--sections", "events,e")
	if !slices.Equal(choices, []string{"events,evidence"}) {
		t.Fatal("repeated comma-separated value suggested", choices)
	}
}

func TestOfflineNativeSchemaCompletion(t *testing.T) {
	t.Parallel()
	complete := offlineCompleter(t)
	for _, test := range []struct {
		args, want []string
	}{
		{[]string{"export", "generate", "ged7", "--living", "Ex"}, []string{"ExcludeAll"}},
		{[]string{"people", "relative-timeline", "I1", "--relatives", "father,mo"}, []string{"father,mother"}},
		{[]string{"people", "relative-timeline", "I1", "--relative-event-classes", "fa"}, []string{"family"}},
		{[]string{"families", "timeline", "F1", "--event-classes", "v"}, []string{"vital", "vocational"}},
		{[]string{"people", "get", "I1", "--profile", "self,fa"}, []string{"self,families"}},
		{[]string{"sources", "list", "--extend", "citation"}, []string{"citation_list"}},
		{[]string{"search", "name", "--type", "person,so"}, []string{"person,source"}},
		{[]string{"search", "name", "--profile", "ref"}, []string{}},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			choices, directive := complete(t, test.args...)
			if !slices.Equal(choices, test.want) || directive != cobra.ShellCompDirectiveNoFileComp {
				t.Fatalf("got %q (%v), want %q", choices, directive, test.want)
			}
		})
	}
}

func TestOfflinePathCompletionDirectives(t *testing.T) {
	t.Parallel()
	complete := offlineCompleter(t)
	for _, args := range [][]string{
		{"--config", "some file"},
		{"api", "POST", "people/", "--file", "some file"},
		{"media", "download", "O1", "--output", "some file"}, {"media", "replace", "O1", "--backup", "some file"},
		{"import", "prepare", "bundle", "--mapping", "some file"}, {"tree", "restore", "backup.gramps", "--receipt", "some file"},
		{"collection", "inspect", "some file"}, {"collection", "show", "some file"},
		{"collection", "people", "some file"}, {"collection", "extract", "some file"},
		{"import", "file", "some file"}, {"import", "match", "some file"},
		{"import", "diff", "some file"}, {"import", "prepare", "some file"},
		{"tree", "restore", "some file"}, {"sync", "apply", "some file"},
		{"media", "upload", "some file"}, {"media", "replace", "O1", "some file"}, {"media", "verify", "O1", "some file"},
		{"media", "import-archive", "some file"},
		{"reconcile", "status", "some file"}, {"reconcile", "repair-primary", "some file"},
		{"reconcile", "apply", "some file"}, {"reconcile", "check", "some file"}, {"reconcile", "recover-media", "some file"},
		{"receipt", "show", "some file"}, {"receipt", "verify", "some file"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			choices, directive := complete(t, args...)
			if len(choices) != 0 || directive != cobra.ShellCompDirectiveDefault {
				t.Fatalf("got %q (%v), want shell filename completion", choices, directive)
			}
		})
	}
	for _, args := range [][]string{
		{"backup", "some dir"},
		{"collection", "inspect", "--media-root", "some dir"}, {"reconcile", "apply", "--staging-dir", "some dir"},
		{"collection", "--media-root", "some dir"},
		{"backup", "media", "some dir"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			choices, directive := complete(t, args...)
			if len(choices) != 0 || directive != cobra.ShellCompDirectiveFilterDirs {
				t.Fatalf("got %q (%v), want shell directory completion", choices, directive)
			}
		})
	}
}

func TestOfflineAtFileCompletion(t *testing.T) {
	complete := offlineCompleter(t)
	dir := t.TempDir()
	// Unchecked text is deliberately invalid as JSON and as a collection. The
	// completion command only lists filenames; input parsing must never run.
	for _, name := range []string{"record with spaces.json", "record-two.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("invalid unchecked input"), 0000); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "folder with spaces"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "folder with spaces", "nested record.json"), nil, 0000); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"input", "options", "data", "text", "filter-rules", "where", "bounds", "match"} {
		var args []string
		switch flag {
		case "options":
			args = []string{"export", "generate", "ged7"}
		case "data":
			args = []string{"api", "POST", "people/"}
		case "text":
			args = []string{"notes", "create"}
		case "filter-rules":
			args = []string{"people", "list"}
		case "where":
			args = []string{"people", "query"}
		case "bounds":
			args = []string{"maps", "media", "edit", "O1"}
		case "match":
			args = []string{"families", "remove-child", "F1", "I1"}
		default:
			args = []string{"people", "edit", "I1"}
		}
		t.Run(flag, func(t *testing.T) {
			value := "@" + filepath.Join(dir, "record w")
			choices, directive := complete(t, append(args, "--"+flag, value)...)
			want := "@" + filepath.Join(dir, "record with spaces.json")
			if !slices.Equal(choices, []string{want}) || directive != cobra.ShellCompDirectiveNoFileComp {
				t.Fatalf("got %q (%v), want %q", choices, directive, want)
			}
		})
	}
	choices, directive := complete(t, "people", "edit", "I1", "--input", "@"+filepath.Join(dir, "folder"))
	if !slices.Equal(choices, []string{"@" + filepath.Join(dir, "folder with spaces") + string(filepath.Separator)}) || directive != cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveNoSpace {
		t.Fatalf("directory continuation: %q (%v)", choices, directive)
	}
	choices, directive = complete(t, "people", "edit", "I1", "--input", "@"+filepath.Join(dir, "folder with spaces")+string(filepath.Separator))
	if !slices.Equal(choices, []string{"@" + filepath.Join(dir, "folder with spaces", "nested record.json")}) || directive != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("inside completed directory: %q (%v)", choices, directive)
	}
	for _, value := range []string{"", "@-", "literal text", "@" + filepath.Join(dir, "missing", "file")} {
		choices, directive := complete(t, "notes", "create", "--text", value)
		want := []string{}
		if value == "" || value == "@-" {
			want = []string{"@-"}
		}
		if !slices.Equal(choices, want) || directive != cobra.ShellCompDirectiveNoFileComp {
			t.Fatalf("%q: %q (%v)", value, choices, directive)
		}
	}
	// Preserve ./ and the directory spelling rather than cleaning a user's path.
	t.Chdir(dir)
	choices, directive = complete(t, "people", "edit", "I1", "--input=@./record w")
	if !slices.Equal(choices, []string{"@./record with spaces.json"}) || directive != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("relative @ path: %q (%v)", choices, directive)
	}
	choices, directive = complete(t, "notes", "create", "--text", "@")
	if !slices.Contains(choices, "@-") || !slices.Contains(choices, "@folder with spaces"+string(filepath.Separator)) || directive != cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveNoSpace {
		t.Fatalf("bare @: %q (%v)", choices, directive)
	}
}

func TestOfflineCompletionSuppressesUnrelatedFiles(t *testing.T) {
	t.Parallel()
	complete := offlineCompleter(t)
	for _, args := range [][]string{
		{"people", "get", "record"}, {"people", "get", "I1", "record"}, {"media", "replace", "record"},
		{"collection", "show", "tree.rmtree", "record"}, {"media", "upload", "file", "record"},
		{"reconcile", "recover-media", "plan.json", "placeholder", "record"},
		{"api", "GET", "record"}, {"bookmarks", "get", "people", "record"},
		{"families", "set-parent", "F1", "--father", "record"}, {"tasks", "create", "record"},
		{"people", "edit", "I1", "--given", "record"}, {"people", "list", "--filter", "record"},
	} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			choices, directive := complete(t, args...)
			if len(choices) != 0 || directive != cobra.ShellCompDirectiveNoFileComp {
				t.Fatalf("got %q (%v), want no filesystem suggestions", choices, directive)
			}
		})
	}
}

func TestOfflineBackupCombinesSubcommandsAndDirectoryArguments(t *testing.T) {
	complete := offlineCompleter(t)
	dir := t.TempDir()
	for _, name := range []string{"saved tree", "media archive", "media"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	choices, directive := complete(t, "backup", "")
	want := []string{"media", "media archive", "saved tree"}
	if !slices.Equal(choices, want) || directive != cobra.ShellCompDirectiveNoFileComp {
		t.Fatal("parent paths broke subcommand completion or included a file", choices, directive)
	}
	choices, directive = complete(t, "backup", "m")
	if !slices.Equal(choices, []string{"media", "media archive"}) || directive != cobra.ShellCompDirectiveNoFileComp {
		t.Fatal("mixed directory/command prefix lost candidates", choices, directive)
	}
	for _, prefix := range []string{"saved", "./media/", "./"} {
		choices, directive = complete(t, "backup", prefix)
		if len(choices) != 0 || directive != cobra.ShellCompDirectiveFilterDirs {
			t.Fatal("path prefix lost native directory navigation", prefix, choices, directive)
		}
	}
}

func TestOfflineShellScriptGeneration(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		for _, noDescriptions := range []bool{false, true} {
			args := []string{"--config", filepath.Join(t.TempDir(), "absent.json"), "completion", shell}
			if noDescriptions {
				args = append(args, "--no-descriptions")
			}
			out, diagnostic, err := execute(t, "", args...)
			if err != nil || out == "" || diagnostic != "" {
				t.Fatal("offline script generation failed", args, diagnostic, err)
			}
			if shell == "fish" && (!strings.Contains(out, `string split --max 1 -- \t `) || strings.Contains(out, `string split --max 1 \t `)) {
				t.Fatal("Fish candidate beginning with a flag still parses as a split option")
			}
		}
	}
}

func TestGeneratedFishCompletesEqualsFormAtDirectory(t *testing.T) {
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("native Fish shell is not installed")
	}
	cleanEnvironment(t)
	dir := t.TempDir()
	binary := clibinary.Path(t)
	t.Setenv("PATH", filepath.Dir(binary)+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, diagnostic, err := execute(t, "", "completion", "fish")
	if err != nil || diagnostic != "" {
		t.Fatal(diagnostic, err)
	}
	script := filepath.Join(dir, "completion.fish")
	if err := os.WriteFile(script, []byte(out), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "folder with spaces"), 0700); err != nil {
		t.Fatal(err)
	}
	line := "grmps notes create --text=@" + filepath.Join(dir, "folder")
	command := exec.Command(fish, "--no-config", "-c", "source $argv[1]; complete -C $argv[2]", script, line)
	command.Env = processEnv(t)
	completed, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(completed), "folder with spaces/") || strings.Contains(string(completed), "unknown option") {
		t.Fatal("Fish equals-form directory completion failed", err, string(completed))
	}
}
