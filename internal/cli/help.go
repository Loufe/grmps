package cli

import (
	"fmt"
	"io"
	"strings"
	"text/template"
	"unicode"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"
)

type helpView struct {
	*cobra.Command
	Columns int
	// brief omits the global flags, which a remote caller learns once.
	brief bool
}

// writeOnlyGlobalFlags matter only when a command writes. Every command
// accepts them, but help lists --max-record-changes only for write commands
// and the commands that check a plan, and --max-image-uploads only for the
// latter, since only saved plans count image uploads.
var writeOnlyGlobalFlags = []string{"max-record-changes", "max-image-uploads"}

func (v helpView) showsFlag(name string) bool {
	_, noGlobal := v.Annotations[noGlobalFlagsAnnotation]
	if (v.brief || noGlobal) && v.Root().PersistentFlags().Lookup(name) != nil {
		return false
	}
	switch name {
	case "max-record-changes":
		return v.Annotations["write"] == "true" || v.Annotations["limits"] == "true"
	case "max-image-uploads":
		return v.Annotations["limits"] == "true"
	}
	return true
}

func (v helpView) LocalFlags() *pflag.FlagSet     { return v.visible(v.Command.LocalFlags()) }
func (v helpView) InheritedFlags() *pflag.FlagSet { return v.visible(v.Command.InheritedFlags()) }
func (v helpView) HasAvailableLocalFlags() bool   { return v.LocalFlags().HasAvailableFlags() }
func (v helpView) HasAvailableInheritedFlags() bool {
	return v.InheritedFlags().HasAvailableFlags()
}

func (v helpView) visible(flags *pflag.FlagSet) *pflag.FlagSet {
	visible := pflag.NewFlagSet(v.Name(), pflag.ContinueOnError)
	flags.VisitAll(func(flag *pflag.Flag) {
		if v.showsFlag(flag.Name) {
			visible.AddFlag(flag)
		}
	})
	return visible
}

const helpCommandHelp = "Show a command's help, the same as --help, or a topic listed under Additional help topics in grmps help."

const helpCommandExample = "  grmps help people edit\n  grmps help writes"

// configureHelp keeps Cobra's usage structure, wrapping prose only for
// terminals; brief help leaves out the global flags.
func configureHelp(root *cobra.Command, brief bool) {
	writeFooter := writeHelpFooter
	if brief {
		writeFooter = mcpWriteHelpFooter
	}
	root.InitDefaultHelpCmd()
	helpCommand, _, _ := root.Find([]string{"help"})
	helpCommand.Short = "Show help for a command or topic"
	helpCommand.Long = helpCommandHelp
	helpCommand.Example = helpCommandExample
	// Cobra's own help prints an unknown topic's usage and succeeds.
	helpCommand.Run, helpCommand.Args = nil, cobra.ArbitraryArgs
	helpCommand.RunE = func(cmd *cobra.Command, args []string) error {
		target, rest, err := cmd.Root().Find(args)
		if err != nil {
			return invalidCommandLine(err)
		}
		if err := commandLookupError(target, rest); err != nil {
			return err
		}
		target.InitDefaultHelpFlag()
		target.InitDefaultVersionFlag()
		return target.Help()
	}
	usageTemplate := helpUsageTemplate(root)
	renderUsage := func(cmd *cobra.Command, out io.Writer) error {
		return usageTemplate.Execute(out, helpView{cmd, helpColumns(out), brief})
	}
	root.SetUsageFunc(func(cmd *cobra.Command) error {
		return renderUsage(cmd, cmd.OutOrStderr())
	})
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		out := cmd.OutOrStdout()
		description := cmd.Long
		if description == "" {
			description = cmd.Short
		}
		if description != "" {
			if _, err := fmt.Fprintf(out, "%s\n\n", wrapHelpText(description, helpColumns(out))); err != nil {
				helpError(cmd, err)
				return
			}
		}
		if cmd.Runnable() || cmd.HasSubCommands() {
			if err := renderUsage(cmd, out); err != nil {
				helpError(cmd, err)
				return
			}
		}
		if cmd.Annotations["write"] == "true" {
			if _, err := fmt.Fprintf(out, "\n%s\n", wrapHelpText(writeFooter, helpColumns(out))); err != nil {
				helpError(cmd, err)
			}
		}
	})
}

// helpError reports a failure to print help, except a reader such as head
// closing the pipe early.
func helpError(cmd *cobra.Command, err error) {
	if !brokenPipe(err) {
		cmd.PrintErrln(err)
	}
}

func helpUsageTemplate(root *cobra.Command) *template.Template {
	usage := strings.NewReplacer(
		".LocalFlags.FlagUsages |", ".LocalFlags.FlagUsagesWrapped .Columns |",
		".InheritedFlags.FlagUsages |", ".InheritedFlags.FlagUsagesWrapped .Columns |",
		"{{rpad .Name .NamePadding }} {{.Short}}", "{{commandHelp .Name .NamePadding .Short $.Columns}}",
		"{{rpad .CommandPath .CommandPathPadding}} {{.Short}}", "{{commandHelp .CommandPath .CommandPathPadding .Short $.Columns}}",
		`Use "{{.CommandPath}} [command] --help" for more information about a command.`, "{{moreHelp .CommandPath .Columns}}",
	).Replace(root.UsageTemplate())
	return template.Must(template.New("usage").Funcs(template.FuncMap{
		"trimTrailingWhitespaces": trimHelpSpace,
		"commandHelp": func(name string, padding int, description string, columns int) string {
			prefix := name + strings.Repeat(" ", max(0, padding-utf8.RuneCountInString(name))) + " "
			return strings.TrimPrefix(wrapHelpWords(description, "  "+prefix, columns), "  ")
		},
		"moreHelp": func(path string, columns int) string {
			return wrapHelpText(fmt.Sprintf("Use %q for more information about a command.", path+" [command] --help"), columns)
		},
	}).Parse(usage))
}

// isTerminal reports whether output goes to an interactive terminal.
func isTerminal(out io.Writer) bool {
	file, ok := out.(interface{ Fd() uintptr })
	return ok && term.IsTerminal(int(file.Fd()))
}

func helpColumns(out io.Writer) int {
	file, ok := out.(interface{ Fd() uintptr })
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return 0
	}
	columns, _, err := term.GetSize(int(file.Fd()))
	if err != nil || columns < 1 {
		return 0
	}
	return columns
}

func trimHelpSpace(s string) string {
	return strings.TrimRightFunc(s, unicode.IsSpace)
}

func wrapHelpText(text string, columns int) string {
	text = trimHelpSpace(text)
	if columns == 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		// Blank lines separate paragraphs; indentation marks literal examples.
		if line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			lines[i] = wrapHelpWords(line, "", columns)
		}
	}
	return strings.Join(lines, "\n")
}

func wrapHelpWords(text, prefix string, columns int) string {
	if columns == 0 {
		return prefix + text
	}
	indent := strings.Repeat(" ", utf8.RuneCountInString(prefix))
	if len(indent) >= columns {
		indent = "  "
	}
	var out strings.Builder
	out.WriteString(prefix)
	length := utf8.RuneCountInString(prefix)
	for i, word := range strings.Fields(text) {
		wordLength := utf8.RuneCountInString(word)
		space := 0
		if i > 0 {
			space = 1
		}
		if length > 0 && length+wordLength+space > columns {
			out.WriteString("\n" + indent)
			length = len(indent)
		} else if space > 0 {
			out.WriteByte(' ')
			length++
		}
		out.WriteString(word)
		length += wordLength
	}
	return out.String()
}

// exampleID returns a synthetic identifier of the record type for help examples.
func exampleID(t resource.Type) string {
	if prefix := t.IDPrefix(); prefix != "" {
		return prefix + "0001"
	}
	return "6b1e0f3a9c2d4e5f"
}

// withArticle prefixes a record noun with its indefinite article.
func withArticle(noun string) string {
	if strings.ContainsAny(noun[:1], "aeiou") {
		return "an " + noun
	}
	return "a " + noun
}
