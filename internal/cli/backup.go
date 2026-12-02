package cli

import (
	"context"
	"time"

	"github.com/Loufe/grmps/internal/backup"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/spf13/cobra"
)

const backupHelp = "Each file is checked before it is saved under a timestamped name; existing files are never overwritten. Missing media files or changes made during the backup exit nonzero but keep the valid files. Large trees can take minutes; --max-wait sets how long to wait for each step."

const backupExample = "  grmps backup ~/gramps-backups\n  grmps backup ~/gramps-backups --no-media"

func (a *app) backupCommand() *cobra.Command {
	var options backup.TreeOptions
	cmd := savedArgument(&cobra.Command{
		Use:     "backup DIR",
		Short:   "Save the tree as Gramps XML and its media as a ZIP in DIR",
		Long:    backupHelp,
		Example: backupExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Directory = args[0]
			return a.runPartial(cmd, options.MaxWait, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return backup.Tree(ctx, client, options)
			})
		},
	}, completeParentDirectory)
	cmd.Flags().BoolVar(&options.NoMedia, "no-media", false, "Save only the tree export")
	positiveDurationFlag(cmd.Flags(), &options.MaxWait, "max-wait", 10*time.Minute, "Longest time to wait for each export or verification step")
	cmd.AddCommand(a.backupMediaCommand())
	return cmd
}

const backupMediaExample = "  grmps backup media ~/gramps-media\n  grmps backup media ~/gramps-media --prune --progress"

const backupMediaHelp = "Downloads each file that is missing locally or whose MD5 differs from the media record's checksum, replacing the local file only once the bytes match. Each original keeps its server path inside DIR; a path that is absolute, leaves DIR or collides with another original, including by case or Unicode normalization, is saved as " + backup.HandleDirectory + "/HANDLE.EXT instead. --prune removes every other file and empty directory in DIR, so use a dedicated directory. For versioned backups point restic, borg or a similar tool at DIR; the plain backup command saves the tree itself."

func (a *app) backupMediaCommand() *cobra.Command {
	var options backup.MirrorOptions
	cmd := savedArgument(&cobra.Command{
		Use:     "media DIR",
		Short:   "Mirror every media original into a plain directory, downloading only new or changed files",
		Long:    backupMediaHelp,
		Example: backupMediaExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Directory = args[0]
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return backup.MirrorMedia(ctx, client, options)
			})
		},
	}, completeDirectory)
	cmd.Flags().BoolVar(&options.Prune, "prune", false, "Remove local files that no longer correspond to a server media original")
	fixedFlag(cmd.Flags(), "prune")
	return cmd
}
