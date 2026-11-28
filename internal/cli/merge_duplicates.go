package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/merge"
	"github.com/spf13/cobra"
)

type duplicateSelectionFlags struct {
	groups, findingIDs []string
	findings           string
	limit              int
}

// duplicateIdentities describe each duplicate rule's identity in help.
var duplicateIdentities = map[resource.Type]string{
	resource.Citations: "the same source and specific page or entry, with equivalent details",
	resource.Sources:   "equivalent title, author, publication and repositories",
	resource.Media:     "identical original files",
	resource.Notes:     "the same type and substantial text",
}

func mergeDuplicatesHelp(kind resource.Type) string {
	identity := duplicateIdentities[kind]
	notes := ""
	if kind != resource.Notes {
		notes = " Identical notes left on the survivor are merged too."
	}
	return fmt.Sprintf("Select groups with --group or from saved audit run output with --findings. Members must still share %[1]s; the lowest Gramps ID survives unless --survivor chooses another.%[2]s Preview with --dry-run, then confirm with --expect REVIEW_HASH. If a batch fails, its error lists the completed, pending and remaining merges; check them and history list before starting again.", identity, notes)
}

func mergeDuplicatesExample(kind resource.Type) string {
	example := kind.IDPrefix() + "0012," + kind.IDPrefix() + "0013"
	return fmt.Sprintf("  grmps %[1]s merge-duplicates --group %[2]s --dry-run\n  grmps %[1]s merge-duplicates --findings @audit.json --limit 25 --expect REVIEW_HASH", kind.Name, example)
}

func (a *app) mergeDuplicatesCommand(kind resource.Type, rule audit.RuleID) *cobra.Command {
	options := merge.DuplicateOptions{Kind: kind}
	var selection duplicateSelectionFlags
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "merge-duplicates",
		Short:       "Merge groups of equivalent duplicate " + kind.Name + " in one batch",
		Long:        mergeDuplicatesHelp(kind),
		Example:     mergeDuplicatesExample(kind),
		Args:        cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(selection.findingIDs) > 0 && selection.findings == "" {
				return fault.InvalidInput(errors.New("--finding requires --findings"))
			}
			findings, err := savedFindings(cmd, selection.findings)
			if err != nil {
				return err
			}
			options.Groups, options.Labels, err = audit.SelectDuplicateGroups(kind, selection.groups, findings, selection.findingIDs, selection.limit)
			if err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return merge.Duplicates(ctx, runtime, options)
			})
		},
	}
	cmd.Flags().StringArrayVar(&selection.groups, "group", nil, "Select one duplicate group as comma-separated "+kind.Singular+" IDs or handles (repeatable)")
	cmd.Flags().StringVar(&selection.findings, "findings", "", "Read "+string(rule)+" groups from audit run JSON in @FILE or @-")
	cmd.Flags().StringArrayVar(&selection.findingIDs, "finding", nil, "Select a finding ID from --findings (repeatable)")
	countLimitFlag(cmd, &selection.limit, 0, "Maximum selected groups, in input order; 0 selects all")
	cmd.Flags().StringArrayVar(&options.Survivors, "survivor", nil, "Choose a selected group's surviving "+kind.Singular+" by ID or handle (repeatable)")
	cmd.Flags().BoolVar(&options.SkipBlocked, "skip-blocked", false, "Skip blocked groups instead of refusing the selection")
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview groups, references, note merges, discards and blockers without writing")
	cmd.Flags().StringArrayVar(&options.Accepted, "accept-discard", nil, "Explicitly accept a listed nonempty field lost from removed "+kind.Name+" (repeatable)")
	return cmd
}

// savedFindings reads findings from audit run JSON in @FILE or @-, in file
// order. Without a value there are no findings.
func savedFindings(cmd *cobra.Command, value string) ([]audit.AuditFinding, error) {
	if value == "" {
		return nil, nil
	}
	if !strings.HasPrefix(value, "@") {
		return nil, fault.InvalidInput(errors.New("--findings needs @FILE or @-"))
	}
	data, err := readInput(cmd, value)
	if err != nil {
		return nil, err
	}
	findings, err := audit.DecodeRunFindings(data)
	if err != nil {
		return nil, fault.InvalidInput(fmt.Errorf("--findings is not audit run JSON: %w", err))
	}
	return findings, nil
}
