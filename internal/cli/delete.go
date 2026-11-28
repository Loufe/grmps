package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const deleteHelp = "The --dry-run preview lists any record still referring to the selection, which blocks the whole deletion; confirm with --expect REVIEW_HASH (see grmps help writes)."

// deleteUnlinkHelp names how to remove the references that block deleting a
// record of each type; a duplicate is better merged, which redirects them.
var deleteUnlinkHelp = map[resource.Type]string{
	resource.Citations: "Unlink a citation with citations detach first, or merge a duplicate citation instead.",
	resource.Events:    "Unlink an event with events detach first, or merge a duplicate event instead.",
	resource.Tags:      "Untag records with TYPE edit ID --remove tag_list=name:NAME first, or merge the tag into another with tags merge.",
}

func recordDeleteHelp(kind resource.Type) string {
	unlink, ok := deleteUnlinkHelp[kind]
	if !ok {
		unlink = "Unlink those references first, or merge a duplicate " + kind.Singular + " instead."
	}
	return deleteHelp + " " + unlink
}

func deleteExample(kind resource.Type) string {
	return "  grmps " + kind.Name + " delete " + exampleID(kind) + " --dry-run\n  grmps " + kind.Name + " delete " + exampleID(kind) + " --expect REVIEW_HASH"
}

func (a *app) deleteCommand(kind resource.Type) *cobra.Command {
	if kind == resource.Notes {
		return a.noteDeleteCommand()
	}
	return a.guardedDeleteCommand(kind, &cobra.Command{
		Short:   "Delete " + kind.Name + " that nothing else refers to",
		Long:    recordDeleteHelp(kind),
		Example: deleteExample(kind),
	}, nil)
}

// guardedDeleteCommand completes cmd as a reviewed batch deletion of kind;
// check, when set, refuses references before the deletion is planned.
func (a *app) guardedDeleteCommand(kind resource.Type, cmd *cobra.Command, check func(context.Context, *gramps.Client, []string) error) *cobra.Command {
	options := write.DeleteOptions{Kind: kind}
	cmd.Annotations = map[string]string{"write": "true"}
	cmd.Use = "delete ID|HANDLE..."
	cmd.Args = cobra.MinimumNArgs(1)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options.Refs = args
		return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
			if check != nil {
				if err := check(ctx, runtime.Client(), args); err != nil {
					return write.Result{}, err
				}
			}
			return runtime.Delete(ctx, options)
		})
	}
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Show full records and incoming references without deleting")
	return cmd
}

const noteDeleteHelp = "The --dry-run preview lists every record still referring to a note. Those references block the deletion unless --unlink lets the server remove the note from them in the same step; a link from another note's text always blocks. --findings selects saved note-import-date findings whose note only repeats its owners' dates, implies --unlink and audits those notes again first. Each owner counts as a record change. Merge a duplicate note instead of deleting it. Confirm with --expect REVIEW_HASH (see grmps help writes)."

const noteDeleteExample = "  grmps notes delete N0042 --unlink --dry-run\n  grmps notes delete --findings @audit.json --limit 12 --dry-run\n  grmps notes delete --findings @audit.json --limit 12 --expect REVIEW_HASH"

// noteDeleteCommand deletes notes selected by ID or from saved
// note-import-date findings, letting the server remove them from their owners
// when asked.
func (a *app) noteDeleteCommand() *cobra.Command {
	options := write.DeleteOptions{Kind: resource.Notes}
	var findings string
	var findingIDs []string
	var limit int
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "delete [ID|HANDLE|@FILE|@-]...",
		Short:       "Delete notes, optionally removing them from the records that own them",
		Long:        noteDeleteHelp,
		Example:     noteDeleteExample,
		Args:        cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if findings == "" && (len(findingIDs) > 0 || cmd.Flags().Changed("limit")) {
				return fault.InvalidInput(errors.New("--finding and --limit require --findings"))
			}
			if findings != "" && len(args) > 0 {
				return fault.InvalidInput(errors.New("select notes by ID or with --findings, not both"))
			}
			refs, err := expandReferences(cmd, args)
			if err != nil {
				return err
			}
			saved, err := savedFindings(cmd, findings)
			if err != nil {
				return err
			}
			var selected []audit.AuditFinding
			if findings != "" {
				if selected, err = audit.SelectDuplicateImportDates(saved, findingIDs, limit); err != nil {
					return err
				}
				if len(selected) == 0 {
					return fault.InvalidInput(fmt.Errorf("--findings has no %s finding whose note only repeats its owners' dates", audit.RuleNoteImportDate))
				}
				refs, options.Unlink = audit.FindingNotes(selected), true
				options.Check = func(ctx context.Context, client *gramps.Client) error {
					return audit.RecheckDuplicateImportDates(ctx, client, selected)
				}
			}
			if len(refs) == 0 {
				return fault.InvalidInput(errors.New("select notes by ID or with --findings"))
			}
			options.Refs = refs
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return runtime.Delete(ctx, options)
			})
		},
	}
	cmd.Flags().BoolVar(&options.Unlink, "unlink", false, "Let the server remove the notes from the records that own them in the same deletion")
	cmd.Flags().StringVar(&findings, "findings", "", "Select "+string(audit.RuleNoteImportDate)+" notes that only repeat their owners' dates from audit run JSON in @FILE or @-")
	cmd.Flags().StringArrayVar(&findingIDs, "finding", nil, "Select a finding ID from --findings (repeatable)")
	countLimitFlag(cmd, &limit, 0, "Maximum selected findings, in input order; 0 selects all")
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Show full records and incoming references without deleting")
	return cmd
}
