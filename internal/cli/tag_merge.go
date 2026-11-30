package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/merge"
	"github.com/spf13/cobra"
)

const tagMergeHelp = "Every record tagged with OTHER is retagged with SURVIVOR, then OTHER is deleted. Name tags by handle or name:NAME. Preview the records that will change with --dry-run, then confirm with --expect REVIEW_HASH. If the merge fails, its error lists the completed, pending and remaining steps; check them and history list before starting again."

const tagMergeExample = "  grmps tags merge name:Research name:research --dry-run\n  grmps tags merge name:Research name:research --expect REVIEW_HASH"

func (a *app) tagMergeCommand() *cobra.Command {
	options := merge.TagOptions{}
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "merge SURVIVOR OTHER",
		Short:       "Merge two tags, keeping the first",
		Long:        tagMergeHelp,
		Example:     tagMergeExample,
		Args:        cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Survivor, options.Other = args[0], args[1]
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return merge.Tags(ctx, runtime, options)
			})
		},
	}
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview the records that will be retagged without writing")
	return cmd
}
