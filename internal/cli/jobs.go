package cli

import (
	"context"
	"encoding/json"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/spf13/cobra"
)

const serverJobListExample = "  grmps server-job list"

const serverJobGetExample = "  grmps server-job get JOB_ID"

const serverJobWaitExample = "  grmps server-job wait JOB_ID --max-wait 30m"

// Server background jobs are called "tasks" by the API. The CLI says
// "server-job" to avoid confusion with Gramps research tasks.
func (a *app) serverJobCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server-job",
		Short: "Check jobs the server runs in the background, such as exports and media archives",
	}
	cmd.AddCommand(&cobra.Command{
		Use:     "list",
		Short:   "List recent background jobs",
		Example: serverJobListExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.get(cmd, "tasks/", nil)
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:     "get ID",
		Short:   "Show one background job",
		Example: serverJobGetExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := job.ValidateID(args[0]); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				status, err := (job.Runtime{Client: client}).Get(ctx, args[0])
				return json.RawMessage(status.JSON), err
			})
		},
	})
	var limits job.NativeOptions
	wait := &cobra.Command{
		Use:     "wait ID",
		Short:   "Wait for a background job to finish; fail if it failed",
		Example: serverJobWaitExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := limits.Validate(); err != nil {
				return err
			}
			if err := job.ValidateID(args[0]); err != nil {
				return err
			}
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (any, error) {
				status, err := (job.Runtime{Client: client, PollInterval: limits.PollInterval}).Wait(ctx, args[0], limits.MaxWait)
				return json.RawMessage(status.JSON), err
			})
		},
	}
	jobFlags(wait, &limits, jobFlagHelp{maxWait: "Give up after this long", pollInterval: statusPollHelp})
	cmd.AddCommand(wait, a.jobDownloadCommand())
	return cmd
}
