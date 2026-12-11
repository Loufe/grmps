package cli

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestHelpWrappingPreservesParagraphsExamplesAndTokens(t *testing.T) {
	t.Parallel()
	prose := "Read René's complete records and preserve every citation."
	example := "  grmps people list --query 'gramps_id=I0001'"
	text := prose + "\n\n" + example + "\n" + "A second paragraph with several words."
	for _, width := range []int{20, 40, 80} {
		out := wrapHelpText(text, width)
		if !strings.Contains(out, "\n\n"+example+"\n") {
			t.Fatalf("width %d changed paragraph or example: %q", width, out)
		}
		if strings.Join(strings.Fields(out), " ") != strings.Join(strings.Fields(text), " ") {
			t.Fatalf("width %d changed words: %q", width, out)
		}
		for _, line := range strings.Split(out, "\n") {
			if line != example && utf8.RuneCountInString(line) > width {
				t.Fatalf("width %d overflow: %q", width, line)
			}
		}
	}
	if got := wrapHelpText(text, 0); got != text {
		t.Fatalf("redirected output changed: %q", got)
	}
	if got := wrapHelpText("Keep https://example.org/a/long/record/location intact.", 20); !strings.Contains(got, "\nhttps://example.org/a/long/record/location\n") {
		t.Fatalf("long token was changed: %q", got)
	}
}

func TestHelpCommandDescriptionsKeepContinuationIndent(t *testing.T) {
	t.Parallel()
	got := wrapHelpWords("Read records with all their citations", "  people  ", 31)
	want := "  people  Read records with all\n          their citations"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestHelpUsageWrapsCommandsFlagsAndGuidance(t *testing.T) {
	t.Parallel()
	root := New("test")
	usage := helpUsageTemplate(root)
	for _, path := range [][]string{nil, {"people"}, {"people", "list"}} {
		cmd, _, err := root.Find(path)
		if err != nil {
			t.Fatal(err)
		}
		cmd.InitDefaultHelpFlag()
		var unwrapped bytes.Buffer
		if err := usage.Execute(&unwrapped, helpView{cmd, 0, false}); err != nil {
			t.Fatal(err)
		}
		for _, width := range []int{40, 80, 120, 160} {
			var out bytes.Buffer
			if err := usage.Execute(&out, helpView{cmd, width, false}); err != nil {
				t.Fatal(err)
			}
			if strings.Join(strings.Fields(out.String()), " ") != strings.Join(strings.Fields(unwrapped.String()), " ") {
				t.Fatalf("%v width %d lost usage content", path, width)
			}
			for _, line := range strings.Split(out.String(), "\n") {
				// Examples are literal commands and are never wrapped.
				if utf8.RuneCountInString(line) > width && !strings.Contains(cmd.Example, line) {
					t.Fatalf("%v width %d overflow: %q", path, width, line)
				}
			}
		}
	}
}

func TestPublicHelpDescriptionsHaveNoHardWrappedProse(t *testing.T) {
	t.Parallel()
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		lines := strings.Split(cmd.Long, "\n")
		for _, line := range lines {
			if strings.TrimRight(line, " \t") != line {
				t.Errorf("%s has trailing whitespace in help: %q", cmd.CommandPath(), line)
			}
		}
		isProse := func(line string) bool {
			return line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t")
		}
		for i := 1; i < len(lines); i++ {
			if isProse(lines[i-1]) && isProse(lines[i]) {
				t.Errorf("%s has a hard break inside prose: %q / %q", cmd.CommandPath(), lines[i-1], lines[i])
			}
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(New("test"))
}

func TestRedirectedHelpKeepsParagraphsFlagsAndExamples(t *testing.T) {
	t.Setenv("COLUMNS", "40")
	for _, path := range [][]string{{"people", "list"}, {"people", "edit"}, {"completion", "bash"}, {"help"}} {
		var out, stderr bytes.Buffer
		args := append(append([]string{}, path...), "--help")
		if err := Run(context.Background(), "test", args, Streams{Out: &out, Err: &stderr}, environment(t)); err != nil {
			t.Fatal(err)
		}
		root := New("test")
		cmd, _, err := root.Find(path)
		if err != nil {
			t.Fatal(err)
		}
		if stderr.Len() != 0 || !strings.HasPrefix(out.String(), cmd.Long+"\n\nUsage:") {
			t.Fatalf("%v changed prose or reported an error: %q / %q", path, out.String(), stderr.String())
		}
		if !strings.Contains(out.String(), "--help") || !strings.Contains(out.String(), "Global Flags:") {
			t.Fatalf("%v lost flags", path)
		}
		if cmd.Example != "" && !strings.Contains(out.String(), "Examples:\n"+cmd.Example) {
			t.Fatalf("%v changed examples", path)
		}
	}
}

func TestHelpExamplesUseExistingCommandsAndFlags(t *testing.T) {
	t.Parallel()
	root := New("test")
	run := map[*cobra.Command]bool{}
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		examples := cmd.Example
		if cmd.IsAdditionalHelpTopicCommand() {
			examples = cmd.Long
		}
		for _, line := range strings.Split(examples, "\n") {
			words := strings.Fields(line)
			if len(words) == 0 || words[0] != "grmps" {
				continue
			}
			target, _, err := root.Find(words[1:])
			if err != nil || target == root {
				t.Errorf("%s example names no command: %q", cmd.CommandPath(), line)
				continue
			}
			run[target] = true
			for _, word := range words[1:] {
				name, ok := strings.CutPrefix(word, "--")
				name, _, _ = strings.Cut(name, "=")
				if ok && target.Flags().Lookup(name) == nil && target.InheritedFlags().Lookup(name) == nil {
					t.Errorf("%s example uses unknown --%s: %q", cmd.CommandPath(), name, line)
				}
			}
			checkItemExample(t, target, words, line)
		}
		if cmd.Parent() != nil && cmd.Parent().Parent() == root && slices.Contains([]string{"list", "show", "get", "create", "edit", "delete"}, cmd.Name()) && cmd.Example == "" {
			t.Errorf("%s has no example", cmd.CommandPath())
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)
	var runnable func(*cobra.Command)
	runnable = func(cmd *cobra.Command) {
		if cmd != root && cmd.Runnable() && !cmd.Hidden && !run[cmd] {
			t.Errorf("no example runs %s", cmd.CommandPath())
		}
		for _, child := range cmd.Commands() {
			runnable(child)
		}
	}
	runnable(root)
}

// checkItemExample requires the --list and --set values of an example to be
// valid for the record type of the command it runs, and add-item lists to
// accept new items.
func checkItemExample(t *testing.T, target *cobra.Command, words []string, line string) {
	t.Helper()
	list, sets := "", []string{}
	for i := 1; i+1 < len(words); i++ {
		value := strings.Trim(words[i+1], "'")
		switch words[i] {
		case "--list":
			list = value
		case "--set":
			sets = append(sets, value)
		}
	}
	if list == "" {
		return
	}
	kind, found := resource.Find(target.Parent().Name())
	if !found {
		t.Errorf("example lists items of no record type: %q", line)
		return
	}
	var err error
	if target.Name() == "add-item" {
		_, err = resource.PrepareItemInsertion(kind, list, nil, sets, resource.ItemPosition{})
	} else {
		_, err = resource.PrepareItemPatch(kind, list, nil, sets)
	}
	if err != nil {
		t.Errorf("example list is invalid for %s: %q: %v", kind.Name, line, err)
	}
}

func TestWriteLimitFlagsAppearOnlyWhereTheyApply(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		args            []string
		records, images bool
	}{{[]string{"people", "get", "--help"}, false, false}, {[]string{"--help"}, false, false}, {[]string{"people", "delete", "--help"}, true, false}, {[]string{"reconcile", "prepare", "--help"}, true, true}, {[]string{"import", "prepare", "--help"}, true, true}} {
		out, _, err := execute(t, "", test.args...)
		if err != nil || strings.Contains(out, "--max-record-changes") != test.records || strings.Contains(out, "--max-image-uploads") != test.images {
			t.Fatalf("%v: want record limit %t and image limit %t: %v", test.args, test.records, test.images, err)
		}
		if !strings.Contains(out, "--lock-timeout") {
			t.Fatalf("%v hides --lock-timeout, which also bounds account-session locks", test.args)
		}
	}
	if _, _, err := execute(t, "", "--max-record-changes", "1", "schema", "people"); err != nil {
		t.Fatal("read command refused a write-only global flag", err)
	}
}

func TestFlagHelpStatesEachDefaultOnce(t *testing.T) {
	t.Parallel()
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		cmd.LocalFlags().VisitAll(func(flag *pflag.Flag) {
			if slices.Contains([]string{"", "0", "false", "[]"}, flag.DefValue) {
				return
			}
			for _, stated := range []string{"(default " + flag.DefValue + ")", "(default: " + flag.DefValue + ")", "(default " + flag.DefValue + ",", "If true (default)"} {
				if strings.Contains(flag.Usage, stated) && (stated != "If true (default)" || flag.DefValue == "true") {
					t.Errorf("%s --%s repeats its printed default: %q", cmd.CommandPath(), flag.Name, flag.Usage)
				}
			}
		})
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(New("test"))
}

func TestHelpTextStaysWithinLengthCeilings(t *testing.T) {
	t.Parallel()
	root := New("test")
	root.InitDefaultCompletionCmd()
	root.InitDefaultHelpCmd()
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		cmd.InitDefaultHelpFlag()
		if words := len(strings.Fields(cmd.Short)); words > 14 {
			t.Errorf("%s Short has %d words, over 14", cmd.CommandPath(), words)
		}
		if words := len(strings.Fields(cmd.Long)); words > 100 && !cmd.IsAdditionalHelpTopicCommand() {
			t.Errorf("%s Long has %d words, over 100", cmd.CommandPath(), words)
		}
		cmd.LocalFlags().VisitAll(func(flag *pflag.Flag) {
			if words := len(strings.Fields(flag.Usage)); words > 25 {
				t.Errorf("%s --%s usage has %d words, over 25", cmd.CommandPath(), flag.Name, words)
			}
		})
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)
}
