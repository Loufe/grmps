package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestEnumFlagsStoreCanonicalChoices(t *testing.T) {
	t.Parallel()
	cmd := &cobra.Command{Use: "test"}
	var single, optional string
	var array, list []string
	enumFlag(cmd, &single, "single", "json", "Format", []string{"json", "text"})
	enumFlag(cmd, &optional, "optional", "", "", []string{"In Progress", "Done"})
	enumArrayFlag(cmd, &array, "array", "Status", []string{"Open", "In Progress"})
	enumListFlag(cmd, &list, "list", []string{"a", "b"}, "Sections", []string{"a", "b", "c"})
	if single != "json" || optional != "" || array != nil || !slices.Equal(list, []string{"a", "b"}) {
		t.Fatal("defaults not applied", single, optional, array, list)
	}
	for flag, usage := range map[string]string{"single": "Format: json or text", "optional": "In Progress or Done", "array": "Status: Open or In Progress", "list": "Sections: a, b or c"} {
		if got := cmd.Flags().Lookup(flag).Usage; got != usage {
			t.Errorf("--%s usage %q, want %q", flag, got, usage)
		}
	}
	if err := cmd.ParseFlags([]string{"--single", " TEXT ", "--optional", "in progress", "--array", "open", "--array=In Progress", "--list", "C", "--list", "a,b"}); err != nil {
		t.Fatal(err)
	}
	if single != "text" || optional != "In Progress" || !slices.Equal(array, []string{"Open", "In Progress"}) || !slices.Equal(list, []string{"c", "a", "b"}) {
		t.Fatal("choices not canonical or lists not replaced then appended", single, optional, array, list)
	}
	if err := cmd.ParseFlags([]string{"--optional", ""}); err != nil || optional != "" {
		t.Fatal("explicit empty did not leave an optional choice unset", optional, err)
	}
	for _, tc := range []struct{ args []string }{
		{[]string{"--single", ""}},
		{[]string{"--single", "xml"}},
		{[]string{"--array", "Open,In Progress"}},
		{[]string{"--list", "a,,b"}},
	} {
		if err := cmd.ParseFlags(tc.args); err == nil {
			t.Errorf("%v accepted", tc.args)
		}
	}
	help := cmd.Flags().FlagUsages()
	if strings.Contains(help, "(default [])") || !strings.Contains(help, "--list strings") || !strings.Contains(help, "--array stringArray") || !strings.Contains(help, "(default [a,b])") || !strings.Contains(help, `(default "json")`) {
		t.Fatal("enum help changed type names or defaults", help)
	}
}

func TestInvalidFlagValuesAreUsageErrorsBeforeRequests(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"types", "list", "--kind", "builtin"}, `invalid argument "builtin" for "--kind" flag: must be all, default or custom`},
		{[]string{"tasks", "list", "--status", "Later"}, `invalid argument "Later" for "--status" flag: "Later" must be Open, In Progress, Blocked or Done`},
		{[]string{"tasks", "list", "--priority", "urgent"}, `for "--priority" flag: must be high, medium or low`},
		{[]string{"people", "show", "I1", "--sections", "names,typo"}, `for "--sections" flag: "typo" must be names, external-ids, events, families, evidence or notes`},
		{[]string{"families", "show", "F1", "--sections", "names"}, `"names" must be parents, children, events, evidence, notes, media or attributes`},
		{[]string{"people", "timeline", "I1", "--event-classes", "vital,sport"}, `"sport" must be academic, custom, family`},
		{[]string{"tree", "verify", "--fail-on", "all"}, `for "--fail-on" flag: must be none, error, warning or any`},
		{[]string{"tree", "verify", "--type", "event"}, `for "--type" flag: must be person or family`},
		{[]string{"people", "clear-primary", "I1", "--primary", "burial"}, `for "--primary" flag: must be birth, death or both`},
		{[]string{"collection", "show", "tree.rmtree", "person:1", "--sections", "typo"}, `"typo" must be families, events, evidence, media or urls`},
		{[]string{"people", "get", "I1", "--result", "raw"}, `invalid argument "raw" for "--result" flag: must be summary, diff or record`},
		{[]string{"people", "get", "I1", "--format", "xml"}, `for "--format" flag: must be auto, json or text`},
		{[]string{"people", "get", "I1", "--error-format", "yaml"}, `for "--error-format" flag: must be text or json`},
		{[]string{"media", "preview", "O1", "--output", "-", "--image-format", "webp"}, `for "--image-format" flag: must be native, png or jpeg`},
		{[]string{"anniversaries", "list", "--month", "13"}, `invalid argument "13" for "--month" flag: must be 1–12`},
		{[]string{"people", "ancestors", "I1", "--generations", "21"}, `for "--generations" flag: must be 1–20`},
		{[]string{"people", "descendants", "I1", "--max-people", "0"}, `for "--max-people" flag: must be 1–10000`},
		{[]string{"places", "show", "P1", "--hierarchy-depth", "11"}, `for "--hierarchy-depth" flag: must be 0–10`},
		{[]string{"events", "show", "E1", "--linked-limit", "-1"}, `for "--linked-limit" flag: must be nonnegative (0 means unbounded)`},
		{[]string{"places", "timeline", "P1", "--max-places", "0"}, `for "--max-places" flag: must be 1–10000`},
	} {
		_, _, err := execute(t, "", append(append([]string{}, base...), tc.args...)...)
		if ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: exit %d, %v; want usage error containing %q", tc.args, ExitCode(err), err, tc.want)
		}
	}
	if requests := server.Requests(); len(requests) != 0 {
		t.Fatalf("invalid flag values made %d requests", len(requests))
	}
}

func TestEarlyErrorFormatMatchesCanonicalChoice(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	_, diagnostic, err := execute(t, "", "--error-format", "JSON", "people", "get", "I1", "--result", "raw")
	if ExitCode(err) != ExitUsage || !strings.HasPrefix(diagnostic, "{") {
		t.Fatalf("--error-format JSON did not report JSON: %v %s", err, diagnostic)
	}
}
