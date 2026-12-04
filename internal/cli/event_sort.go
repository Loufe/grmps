package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const eventSortHelp = "Undated events stay last and ties keep their order; chosen main birth and death events and all evidence are kept, and a person sort that would change them is refused. Preview with --dry-run and apply with its --expect review hash. It needs permission to edit records and to view private ones."

func eventSortExample(kind resource.Type) string {
	return "  grmps " + kind.Name + " sort-events " + exampleID(kind) + " --dry-run\n  grmps " + kind.Name + " sort-events " + exampleID(kind) + " --expect REVIEW_HASH"
}

func (a *app) eventSortCommand(kind resource.Type) *cobra.Command {
	options := write.EventSort{Kind: kind}
	cmd := &cobra.Command{
		Use:         "sort-events ID|HANDLE",
		Short:       "Sort a " + kind.Singular + "'s events by date",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{"write": "true"},
		Long:        eventSortHelp,
		Example:     eventSortExample(kind),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref = args[0]
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.SortEvents(ctx, options)
			})
		},
	}
	cmd.Flags().BoolVar(&options.Descending, "descending", false, "Sort dated events newest first; undated events remain last")
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview the new order without writing")
	return cmd
}
