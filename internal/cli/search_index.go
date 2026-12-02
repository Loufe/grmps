package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

const searchIndexStatusHelp = "Counts cover only records your account can see, and equal counts do not prove the full-text index is up to date. --job follows an existing rebuild job."

const searchIndexStatusExample = "  grmps search-index status"

const searchIndexRebuildHelp = "Starts a background job that updates the full-text index without changing records; --full rebuilds it from scratch. An incremental rebuild requested while another runs joins it, so the job ID is that rebuild's, which runs once more to cover the request. Without --wait the job ID is returned."

const searchIndexRebuildExample = "  grmps search-index rebuild --wait\n  grmps search-index rebuild --full"

func (a *app) searchIndexCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search-index",
		Short: "Check and rebuild the full-text search index",
	}
	var jobID string
	status := &cobra.Command{
		Use:     "status",
		Short:   "Show how many records the search index holds",
		Long:    searchIndexStatusHelp,
		Example: searchIndexStatusExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if jobID != "" {
				if err := job.ValidateID(jobID); err != nil {
					return err
				}
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				result, err := endpoint.SearchIndexStatus(ctx, client)
				if err != nil || jobID == "" {
					return result, err
				}
				status, err := (job.Runtime{Client: client}).Get(ctx, jobID)
				result.ObservedJob = status.Record
				return result, err
			})
		},
	}
	status.Flags().StringVar(&jobID, "job", "", "Observe an existing rebuild job ID without dispatching work")
	var options endpoint.SearchIndexRebuildOptions
	rebuild := &cobra.Command{
		Use:     "rebuild",
		Short:   "Rebuild the search index, incrementally or in full",
		Long:    searchIndexRebuildHelp,
		Example: searchIndexRebuildExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return endpoint.RebuildSearchIndex(ctx, client, options)
			})
		},
	}
	rebuild.Flags().BoolVar(&options.Full, "full", false, "Perform a full rebuild instead of incremental indexing")
	jobFlags(rebuild, &options.NativeOptions, phasedJobHelp(false))
	cmd.AddCommand(status, rebuild)
	return cmd
}
