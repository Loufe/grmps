package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/spf13/cobra"
)

type jobDownloadOptions struct {
	job.DownloadJobOptions
	output string
}

const jobDownloadExample = "  grmps server-job download JOB_ID --wait --output tree.ged"

const jobDownloadHelp = "Saves the finished job's file to a new --output file, or - for standard output; --wait waits for the job first. Waiting stops locally without cancelling the job. Export and report files can be downloaded only once, so check a failed transfer before generating again; a media archive stays until the server's export retention ends."

func (a *app) jobDownloadCommand() *cobra.Command {
	var options jobDownloadOptions
	cmd := &cobra.Command{
		Use:     "download ID",
		Short:   "Download the file produced by an export, report or media-archive job",
		Example: jobDownloadExample,
		Long:    jobDownloadHelp,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.ID = args[0]
			if err := job.ValidateID(options.ID); err != nil {
				return err
			}
			return runDelivery(a, cmd, options.output, a.timeout, func(ctx context.Context, client *gramps.Client, claim deliverFunc) (*job.DownloadReport, error) {
				return job.DownloadJob(ctx, client, options.DownloadJobOptions, claim)
			})
		},
	}
	outputFlag(cmd, &options.output, "New destination file, or - for unchanged raw stdout")
	requireFlags(cmd, "output")
	jobFlags(cmd, &options.NativeOptions, jobFlagHelp{wait: "Wait for the existing job if it is not complete", maxWait: "Maximum time for observing and downloading this job", pollInterval: statusPollHelp})
	return cmd
}
