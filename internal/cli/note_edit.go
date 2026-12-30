package cli

import (
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const noteEditHelp = "Use notes patch to edit a passage and move style ranges with the text. Here --text replaces the whole note and retains existing style offsets unless you clear them with --set text.tags=[]. See notes create --help for the style syntax."

const noteEditExample = "  grmps notes edit N0001 --text @transcript.txt --dry-run\n  grmps notes edit N0001 --type Transcript --style italic=0:12"

func (a *app) noteEditCommand() *cobra.Command {
	var options write.NoteEdit
	var text, kind string
	var preformatted bool
	cmd, flags := recordMutationCommand(resource.Notes, false, &cobra.Command{
		Use:     "edit ID|HANDLE",
		Short:   "Edit a note's text, type, formatting or evidence",
		Long:    noteEditHelp,
		Example: noteEditExample,
	}, "Preview all changes without writing")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var err error
		if options.MutationInput, err = flags.resolve(cmd, args); err != nil {
			return err
		}
		if options.Text, err = readNoteText(cmd, text); err != nil {
			return err
		}
		options.Type, options.Preformatted = changedFlag(cmd, "type", kind), changedFlag(cmd, "preformatted", preformatted)
		run, err := options.Prepare()
		if err != nil {
			return err
		}
		return a.runMutation(cmd, run)
	}
	inputFlag(cmd, &text, "text", "Text, @FILE or @-; preserves whitespace")
	cmd.Flags().StringVar(&kind, "type", "", "Note type, e.g. Research or Transcript")
	cmd.Flags().BoolVar(&preformatted, "preformatted", false, "Preserve layout; explicit false clears preformatted mode")
	cmd.Flags().StringArrayVar(&options.Styles, "style", nil, "Append TYPE=START:END[=VALUE] (Unicode offsets; repeatable)")
	return cmd
}
