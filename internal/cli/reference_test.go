package cli

import (
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestLongDescriptionsReferenceAvailableFlags(t *testing.T) {
	t.Parallel()
	// Cross-command examples are valid only when their target actually owns the
	// named flag. Keep these narrow; shared sibling help should fail this test.
	references := map[string]map[string][]string{
		"grmps media faces detect": {"input": {"media", "faces", "tag"}, "face": {"media", "faces", "tag"}},
		"grmps media missing":      {"missing": {"media", "replace"}},
		"grmps notes delete":       {"remove": {"people", "edit"}},
		"grmps tags delete":        {"remove": {"people", "edit"}},
	}
	root := New("test")
	root.InitDefaultCompletionCmd()
	root.InitDefaultHelpCmd()
	// Help topics describe flags shared by many commands, so each flag they
	// name must belong to at least one command.
	owned := map[string]bool{}
	var collect func(*cobra.Command)
	collect = func(cmd *cobra.Command) {
		cmd.InitDefaultHelpFlag()
		cmd.Flags().VisitAll(func(flag *pflag.Flag) { owned[flag.Name] = true })
		cmd.PersistentFlags().VisitAll(func(flag *pflag.Flag) { owned[flag.Name] = true })
		for _, child := range cmd.Commands() {
			collect(child)
		}
	}
	collect(root)
	flags := regexp.MustCompile(`--([a-z][a-z0-9-]*)`)
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		cmd.InheritedFlags()
		for _, match := range flags.FindAllStringSubmatch(cmd.Long, -1) {
			name := match[1]
			if cmd.IsAdditionalHelpTopicCommand() {
				if !owned[name] {
					t.Errorf("help topic %s describes --%s, which no command has", cmd.Name(), name)
				}
				continue
			}
			if name == "prefix" && (cmd.CommandPath() == "grmps completion bash" || cmd.CommandPath() == "grmps completion zsh") {
				continue
			} // Cobra's Homebrew examples.
			if target := references[cmd.CommandPath()][name]; target != nil {
				other, _, err := root.Find(target)
				if err != nil || other.Flags().Lookup(name) == nil {
					t.Errorf("invalid cross-command flag reference %s --%s", target, name)
				}
				continue
			}
			if cmd.Flags().Lookup(name) == nil && cmd.InheritedFlags().Lookup(name) == nil && cmd.PersistentFlags().Lookup(name) == nil {
				t.Errorf("%s describes unavailable --%s", cmd.CommandPath(), name)
			}
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)
}

func TestReferenceKeepsGlobalFlagsOnceAndGroupFlagsAvailable(t *testing.T) {
	t.Parallel()
	reference := CommandReference()
	if count := strings.Count(reference, "Timeout for each HTTP request"); count != 1 {
		t.Fatal("repeated or missing global flags", count)
	}
	start := strings.Index(reference, "## grmps collection extract\n")
	if start < 0 {
		t.Fatal("collection extract missing")
	}
	end := strings.Index(reference[start+1:], "\n## ") + start + 1
	if !strings.Contains(reference[start:end], "--media-root") {
		t.Fatal("inherited collection media-root flag disappeared")
	}
	for _, section := range []string{"## grmps writes\n", "## grmps output\n", "## grmps input\n"} {
		start := strings.Index(reference, section)
		end := strings.Index(reference[start+1:], "\n## ") + start + 1
		if start < 0 || strings.Contains(reference[start:end], "Usage:") {
			t.Fatal("help topic missing or rendered with usage", section)
		}
	}
	if !strings.Contains(reference, "## grmps people delete\n\n") || strings.Count(reference, "see [grmps writes](#grmps-writes)") < 100 || strings.Contains(reference, writeHelpFooter) {
		t.Fatal("reference does not mark write commands itself")
	}
	root := New("test")
	cmd, _, err := root.Find([]string{"people", "get"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd.UsageString(), "Timeout for each HTTP request") {
		t.Fatal("documentation changed real help")
	}
}

func TestWriteClassificationUsesMetadataRatherThanSubcommandNames(t *testing.T) {
	t.Parallel()
	a := &app{env: environment(t)}
	root := a.command("test")
	extra := &cobra.Command{Use: "add", Short: "Read-only helper", RunE: func(*cobra.Command, []string) error { return nil }}
	a.writeResults(extra)
	if extra.Annotations["write"] == "true" {
		t.Fatal("subcommand name classified a write")
	}
	for _, topic := range []string{"writes", "output", "input"} {
		cmd, _, err := root.Find([]string{topic})
		if err != nil || !cmd.IsAdditionalHelpTopicCommand() || cmd.Annotations["write"] == "true" {
			t.Fatal("help topic is a command or a write", topic, err)
		}
	}
	for _, path := range [][]string{{"people", "edit"}, {"families", "remove-child"}, {"events", "create"}, {"bookmarks", "add"}, {"maps", "media", "edit"}, {"reconcile", "apply"}} {
		cmd, _, err := root.Find(path)
		if err != nil || cmd.Annotations["write"] != "true" {
			t.Fatal("mutation lacks explicit metadata", path, err)
		}
	}
}
