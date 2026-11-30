package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/media"
	"github.com/spf13/cobra"
)

const mediaReplaceExample = "  grmps media replace O0001 better-scan.jpg --overwrite --backup old-scan.jpg --dry-run\n  grmps media replace O0001 better-scan.jpg --overwrite --backup old-scan.jpg --expect REVIEW_HASH\n  grmps media replace O0001 scan-0042.jpg --missing"

const mediaReplaceHelp = "Replacing a file needs --overwrite and the --expect REVIEW_HASH from a --dry-run preview; --missing instead restores a file the server has lost, which must match the recorded checksum. --backup first saves the previous file and its details. The title, links and evidence are kept and checked afterwards."

func (a *app) mediaReplaceCommand() *cobra.Command {
	var options media.ReplaceOptions
	cmd := pathArgument(&cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "replace GRAMPS_ID|HANDLE FILE",
		Short:       "Replace a media record's file, keeping its details",
		Example:     mediaReplaceExample,
		Long:        mediaReplaceHelp,
		Args:        cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref, options.File = args[0], args[1]
			if err := options.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			if err := validateRegularInput(cmd, options.File); err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return media.Replace(ctx, runtime, options)
			})
		},
	}, 1, completeFile)
	cmd.Flags().BoolVar(&options.Overwrite, "overwrite", false, "Explicitly replace the original bytes")
	cmd.Flags().BoolVar(&options.Missing, "missing", false, "Restore only a missing original with its exact recorded checksum")
	cmd.MarkFlagsMutuallyExclusive("overwrite", "missing")
	cmd.Flags().StringVar(&options.MIME, "mime", "", "New file MIME type (default extension or content detection)")
	savedFileFlag(cmd, &options.Backup, "backup", "Save previous original here and metadata in FILE.json before replacement")
	attachReviewFlags(cmd, expectRequiredWith("overwrite"), &options.DryRun, &options.Expect, "Preview the checked file and target without changing files or records")
	return cmd
}
