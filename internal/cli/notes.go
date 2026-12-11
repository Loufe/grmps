package cli

import (
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const noteCreateHelp = "Create a note from --text, --input or --set, optionally attached to records with --to. Text keeps its whitespace and --preformatted keeps its layout in Gramps. Styles use TYPE=START:END[=VALUE] with character offsets, such as bold=0:5 or fontcolor=0:5=#cc0000; types are bold, italic, underline, strikethrough, superscript, subscript, fontface, fontsize, fontcolor, highlight and link. Common note types are Research, Transcript and General."

const noteCreateExample = "  grmps notes create --type Transcript --text @transcript.txt --preformatted\n  grmps notes create --to person:I0001 --text 'Maria: census' --style bold=0:5\n  grmps notes create --to citation:C0012 --text @- --dry-run"

func (a *app) noteCreateCommand() *cobra.Command {
	var options write.NoteCreate
	var text, kind string
	var preformatted bool
	cmd, flags := recordMutationCommand(resource.Notes, true, &cobra.Command{
		Use:     "create [flags]",
		Short:   "Create a plain or styled note, optionally attached to records",
		Long:    noteCreateHelp,
		Example: noteCreateExample,
	}, "Preview creation and all attachments without writing")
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
			return fault.InvalidInput(err)
		}
		return a.runMutationAs(cmd, run, linkedSummary)
	}
	cmd.Flags().StringArrayVar(&options.To, "to", nil, "Optional subject as TYPE:ID or TYPE:HANDLE (repeatable)")
	cmd.Flags().StringVar(&kind, "type", "Research", "Note type; defaults to Research unless supplied in input")
	inputFlag(cmd, &text, "text", "Note text, @FILE, or @- for stdin; preserves whitespace")
	cmd.Flags().BoolVar(&preformatted, "preformatted", false, "Display preformatted text; explicit false overrides input")
	cmd.Flags().StringArrayVar(&options.Styles, "style", nil, "Append TYPE=START:END[=VALUE] using Unicode character offsets (repeatable)")
	return cmd
}

func readNoteText(cmd *cobra.Command, text string) (*string, error) {
	if !cmd.Flags().Changed("text") {
		return nil, nil
	}
	body, err := readInput(cmd, text)
	if err != nil {
		return nil, err
	}
	return new(string(body)), nil
}
