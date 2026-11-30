package cli

import (
	"io"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func (r writeReport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	r.RenderText(p, r.changes)
	p.Fields(output.Field("Error", r.Error))
	if r.Result != nil {
		p.Line()
		p.Document(r.Result)
	}
	if r.Details != nil {
		p.Line()
		p.Document(r.Details)
	}
	return p.Err()
}

type applyText struct {
	preview output.Text
	command string
}

func (t applyText) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(t.preview)
	p.Fields(output.Field("Apply", t.command))
	return p.Err()
}

func (a *app) withApplyCommand(cmd *cobra.Command, value any) any {
	preview, ok := value.(output.Text)
	if !ok {
		return value
	}
	head, ok := value.(interface{ ReviewPreview() write.PreviewHead })
	if !ok || !head.ReviewPreview().DryRun {
		return value
	}
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	if !dryRun {
		return value
	}
	var missing []string
	if flags, ok := value.(interface{ ApplyFlags() []string }); ok {
		missing = flags.ApplyFlags()
	}
	return applyText{preview, a.applyCommand(cmd, head.ReviewPreview().ReviewHash, missing)}
}

// replayFlags snapshots the original arguments before handlers open input files.
func replayFlags(cmd *cobra.Command) []string {
	var words []string
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		switch flag.Name {
		case "dry-run", "expect", "format", "pretty", "jq", "jq-exit-status", "jq-raw-output", "result", "save":
			return
		}
		name := "--" + flag.Name + "="
		if values, ok := flag.Value.(pflag.SliceValue); ok {
			if flag.Value.Type() == "stringArray" {
				for _, item := range values.GetSlice() {
					words = append(words, name+output.ShellWord(item))
				}
			} else {
				csv := strings.TrimSuffix(strings.TrimPrefix(flag.Value.String(), "["), "]")
				words = append(words, name+output.ShellWord(csv))
			}
			return
		}
		words = append(words, name+output.ShellWord(replayValue(flag)))
	})
	return words
}

func replayValue(flag *pflag.Flag) string {
	value := flag.Value.String()
	if flag.Name == "input" || flag.Name == "data" {
		var document any
		if jsoninput.Decode([]byte(value), &document) == nil && containsSecret(document) {
			return "@INPUT_FILE"
		}
	}
	return value
}

func containsSecret(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if endpoint.SecretKey(key) || containsSecret(child) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(value, containsSecret)
	}
	return false
}

func (a *app) applyCommand(cmd *cobra.Command, hash string, missing []string) string {
	words := []string{cmd.CommandPath()}
	specialArgs := slices.ContainsFunc(a.commandArgs, func(arg string) bool { return strings.HasPrefix(arg, "-") })
	if !specialArgs {
		words = appendShellWords(words, a.commandArgs)
	}
	words = append(words, a.applyFlags...)
	for _, name := range missing {
		if flag := cmd.Flags().Lookup(name); flag != nil && !flag.Changed {
			words = append(words, "--"+name, strings.ToUpper(name)+"_FILE")
		}
	}
	if hash != "" && cmd.Flags().Lookup("expect") != nil {
		words = append(words, "--expect", output.ShellWord(hash))
	}
	if specialArgs {
		words = appendShellWords(append(words, "--"), a.commandArgs)
	}
	return strings.Join(words, " ")
}

func appendShellWords(words, args []string) []string {
	for _, arg := range args {
		words = append(words, output.ShellWord(arg))
	}
	return words
}
