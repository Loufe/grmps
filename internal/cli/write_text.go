package cli

import (
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func (r writeReport) RenderText(p *output.Layout) {
	r.RenderDiff(p, r.changes)
	write.RenderWarnings(p, r.Warnings)
	p.Fields(output.Field("Error", r.Error))
	if r.Result != nil {
		p.Line()
		p.Document(r.Result)
	}
	if r.Details != nil {
		p.Line()
		p.Document(r.Details)
	}
}

type applyText struct {
	preview     output.Text
	instruction string
}

func (t applyText) RenderText(p *output.Layout) {
	p.Document(t.preview)
	p.Fields(output.Field("Apply", t.instruction))
}

func (a *app) withApplyCommand(cmd *cobra.Command, value output.Text) output.Text {
	head, ok := value.(interface{ ReviewPreview() write.PreviewHead })
	if !ok {
		return value
	}
	preview := head.ReviewPreview()
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	if !preview.DryRun || !dryRun {
		return value
	}
	missing := missingApplyFlags(cmd, value)
	hash := preview.ReviewHash
	if cmd.Flags().Lookup("expect") == nil {
		hash = ""
	}
	if a.env.Scope.Remote {
		return applyText{value, mcpApplyHint(a.env.Scope.Writes, hash != "", missing)}
	}
	return applyText{value, a.applyCommand(cmd, hash, missing)}
}

func missingApplyFlags(cmd *cobra.Command, value output.Text) []output.Flag {
	preview, ok := value.(interface{ ApplyFlags() []string })
	if !ok {
		return nil
	}
	var missing []output.Flag
	for _, name := range preview.ApplyFlags() {
		if flag := cmd.Flags().Lookup(name); flag != nil && !flag.Changed {
			missing = append(missing, output.Flag{Name: name, Value: strings.ToUpper(name) + "_FILE"})
		}
	}
	return missing
}

func mcpApplyHint(scope WriteScope, hasReviewHash bool, missing []output.Flag) string {
	const repeat = "Repeat the command arguments and input, omitting any --dry-run argument. "
	hint := repeat + "Use gramps_write and omit the dry_run tool field."
	switch {
	case hasReviewHash && scope == AllWrites:
		hint = repeat + "Use gramps_reviewed_write and put the review hash in the tool's expect field."
	case hasReviewHash:
		hint += " Pass the review hash with --expect."
	}
	for _, flag := range missing {
		hint += " Supply --" + flag.Name + " for the apply call."
	}
	return hint
}

// replayFlags snapshots the original arguments before handlers open input files.
func replayFlags(cmd *cobra.Command) []output.Flag {
	var flags []output.Flag
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		switch flag.Name {
		case "dry-run", "expect", "format", "pretty", "jq", "jq-exit-status", "jq-raw-output", "result", "save":
			return
		}
		if values, ok := flag.Value.(pflag.SliceValue); ok {
			if flag.Value.Type() == "stringArray" {
				for _, item := range values.GetSlice() {
					flags = append(flags, output.Flag{Name: flag.Name, Value: item})
				}
			} else {
				csv := strings.TrimSuffix(strings.TrimPrefix(flag.Value.String(), "["), "]")
				flags = append(flags, output.Flag{Name: flag.Name, Value: csv})
			}
			return
		}
		flags = append(flags, output.Flag{Name: flag.Name, Value: replayValue(flag)})
	})
	return flags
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

func (a *app) applyCommand(cmd *cobra.Command, hash string, missing []output.Flag) string {
	flags := slices.Concat(a.applyFlags, missing)
	if hash != "" {
		flags = append(flags, output.Flag{Name: "expect", Value: hash})
	}
	return output.Command(strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" "), flags, a.commandArgs...)
}
