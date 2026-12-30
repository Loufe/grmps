package cli

import (
	"context"
	"errors"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

func (a *app) notePatchCommand() *cobra.Command {
	var text, before, after, replace string
	var appendText bool
	var review write.Review
	cmd := &cobra.Command{
		Use:         "patch ID|HANDLE --text TEXT",
		Short:       "Replace one passage or insert text while preserving note styles and links",
		Long:        "Choose one literal anchor that occurs once, or append at the end. Include any desired spaces or newlines in the supplied text. Styles move with the original characters. A replacement inside a style inherits it. A replacement that crosses a style boundary or erases a range is refused. Use --expect with the preview hash to reject changes since review.",
		Example:     "  grmps notes patch N0001 --before 'Sources' --text @paragraph.txt --dry-run\n  grmps notes patch N0001 --before 'Sources' --text @paragraph.txt --expect REVIEW_HASH",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{"write": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			patch := write.NotePatch{Ref: args[0], Review: review}
			switch {
			case appendText:
				patch.Mode = "append"
			case cmd.Flags().Changed("before"):
				patch.Mode, patch.Anchor = "before", before
			case cmd.Flags().Changed("after"):
				patch.Mode, patch.Anchor = "after", after
			case cmd.Flags().Changed("replace"):
				patch.Mode, patch.Anchor = "replace", replace
			default:
				return fault.InvalidInput(errors.New("choose a patch position"))
			}
			body, err := readInput(cmd, text)
			if err != nil {
				return err
			}
			patch.Text = string(body)
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.PatchNote(ctx, patch)
			})
		},
	}
	inputFlag(cmd, &text, "text", "New text, @FILE or @- including whitespace")
	cmd.Flags().StringVar(&before, "before", "", "Insert before this unique text")
	cmd.Flags().StringVar(&after, "after", "", "Insert after this unique text")
	cmd.Flags().StringVar(&replace, "replace", "", "Replace this unique text")
	cmd.Flags().BoolVar(&appendText, "append", false, "Append to the end of the note")
	requireFlags(cmd, "text")
	cmd.MarkFlagsOneRequired("before", "after", "replace", "append")
	cmd.MarkFlagsMutuallyExclusive("before", "after", "replace", "append")
	attachReviewFlags(cmd, expectOptional, &review.DryRun, &review.Expect, "Preview the edited note without writing")
	return cmd
}
