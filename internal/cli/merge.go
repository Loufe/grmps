package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/merge"
	"github.com/spf13/cobra"
)

const mergeHelp = "The first record survives and the second is removed, with its references moved to the survivor; its notes, citations and other lists join the survivor. Preview with --dry-run to see what would be lost, then confirm with --expect REVIEW_HASH; differing fields that the merge would discard need --accept-discard FIELD."

func mergeExample(kind resource.Type) string {
	first := exampleID(kind)
	second := first[:len(first)-1] + "2"
	pair := "  grmps " + kind.Name + " merge " + first + " " + second
	return pair + " --dry-run\n" + pair + " --expect REVIEW_HASH"
}

func (a *app) mergeCommand(kind resource.Type) *cobra.Command {
	options := merge.Options{Kind: kind}
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "merge SURVIVOR OTHER",
		Short:       "Merge two duplicate " + kind.Name + ", keeping the first",
		Long:        mergeHelp,
		Example:     mergeExample(kind),
		Args:        cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Survivor, options.Other = args[0], args[1]
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return merge.Run(ctx, runtime, options)
			})
		},
	}
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview the records it changes, what joins the survivor, survivor values it replaces, discarded values and blockers without writing")
	cmd.Flags().StringArrayVar(&options.Accepted, "accept-discard", nil, "Explicitly accept a listed nonempty field lost from the removed record (repeatable)")
	return cmd
}
