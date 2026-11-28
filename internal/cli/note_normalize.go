package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const noteNormalizeHelp = "Select notes by ID, from an @FILE list or from saved audit run output with --findings. --decode-entities turns text such as &amp; into & and keeps styles in place; check transcriptions first, since escaped text can be genuine. --retype FROM=TO renames one note type. Preview with --dry-run, then confirm with --expect REVIEW_HASH. If a batch fails, its error lists the completed, pending and remaining notes; check them and history list before starting again."

const noteNormalizeExample = "  grmps notes normalize N0030 N0104 --decode-entities --dry-run\n  grmps notes normalize --findings @audit.json --decode-entities --limit 25 --expect REVIEW_HASH"

func (a *app) noteNormalizeCommand() *cobra.Command {
	options := write.NoteNormalizeOptions{}
	var retype, findings string
	var findingIDs []string
	var limit int
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "normalize [ID|HANDLE|@FILE|@-]...",
		Short:       "Decode HTML entities or rename a note type across many notes in one batch",
		Long:        noteNormalizeHelp,
		Example:     noteNormalizeExample,
		Args:        cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(findingIDs) > 0 && findings == "" {
				return fault.InvalidInput(errors.New("--finding requires --findings"))
			}
			if retype != "" {
				from, to, ok := strings.Cut(retype, "=")
				if !ok || from == "" {
					return fault.InvalidInput(errors.New("--retype needs FROM=TO"))
				}
				options.RetypeFrom, options.Retype = from, to
			}
			refs, err := expandReferences(cmd, args)
			if err != nil {
				return err
			}
			selected, err := savedFindings(cmd, findings)
			if err != nil {
				return err
			}
			refs, err = audit.SelectNoteRefs(refs, selected, findingIDs, limit)
			if err != nil {
				return err
			}
			options.Refs = refs
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return runtime.NormalizeNotes(ctx, options)
			})
		},
	}
	cmd.Flags().BoolVar(&options.DecodeEntities, "decode-entities", false, "Decode terminated HTML entities once, moving style ranges with the text")
	cmd.Flags().StringVar(&retype, "retype", "", "Change notes of exact type FROM to TO, as FROM=TO")
	cmd.Flags().StringVar(&findings, "findings", "", "Select notes from audit run JSON in @FILE or @-")
	cmd.Flags().StringArrayVar(&findingIDs, "finding", nil, "Select a finding ID from --findings (repeatable)")
	countLimitFlag(cmd, &limit, 0, "Maximum selected notes, in input order; 0 selects all")
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview changed, unchanged and skipped notes without writing")
	return cmd
}
