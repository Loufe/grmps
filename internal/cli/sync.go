package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

const syncStatusHelp = "Gramps desktop must run the same Gramps major and minor version as the server. Media files are not included."

const syncStatusExample = "  grmps sync status"

const syncChangesExample = "  grmps sync changes --after-id 1234 --limit 0"

const syncChangesHelp = "--after-id is the last change ID the desktop has seen; if it no longer exists, the history was reset and a full comparison is needed. A complete result includes baseline_candidate, the ID to record once the desktop has applied every change and copied its media. Media files are not included; export generate gramps gives a full copy of the tree."

func (a *app) syncCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "sync",
		Short: "Exchange changes with Gramps desktop through its sync addon",
	}
	root.AddCommand(&cobra.Command{
		Use:     "status",
		Short:   "Show the tree ID, content fingerprint and latest change ID for synchronization",
		Long:    syncStatusHelp,
		Example: syncStatusExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				return endpoint.SyncStatus(ctx, client)
			})
		},
	})
	var after string
	var size, limit int
	changes := &cobra.Command{
		Use:     "changes",
		Short:   "List the changes after a change ID, with full before and after records",
		Example: syncChangesExample,
		Long:    syncChangesHelp,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := endpoint.ValidateTransactionID(after); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				return endpoint.SyncChanges(ctx, client, after, size, limit)
			})
		},
	}
	changes.Flags().StringVar(&after, "after-id", "", "Exact previous transaction ID (0 starts at the beginning)")
	requireFlags(changes, "after-id")
	positiveIntFlag(changes, &size, "page-size", defaultPageSize, "Changes per page")
	countLimitFlag(changes, &limit, 100, "Maximum returned transactions; 0 reads the full interval")
	root.AddCommand(changes, a.nativeImportCommand("sync"))
	return root
}
