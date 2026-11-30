package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/native"
	"github.com/spf13/cobra"
)

const treeMaintenanceHelp = "Preview with --dry-run, then confirm with --expect REVIEW_HASH. The server runs it as a background job; until it finishes, later writes from this CLI wait. If the command is interrupted, check the job with tree pending status and release it with tree pending release."

func treeMaintenanceExample(action string) string {
	return "  grmps tree " + action + " --dry-run\n  grmps tree " + action + " --expect REVIEW_HASH --wait=false"
}

func (a *app) treeMaintenanceCommand(action string) *cobra.Command {
	var options job.NativeOptions
	var dryRun bool
	var expect string
	cmd := &cobra.Command{
		Use:         action + " [TREE_ID|-]",
		Short:       map[string]string{"repair": "Run the Gramps database repair on a tree", "migrate": "Upgrade a tree's database to the current Gramps schema"}[action],
		Annotations: map[string]string{"write": "true"},
		Args:        cobra.MaximumNArgs(1),
		Long:        treeMaintenanceHelp,
		Example:     treeMaintenanceExample(action),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := "-"
			if len(args) > 0 {
				target = args[0]
			}
			if err := endpoint.ArtifactID(target); err != nil {
				return fault.InvalidInput(err)
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return native.TreeMaintenance(ctx, runtime, target, action, dryRun, expect, options)
			})
		},
	}
	jobFlags(cmd, &options, phasedJobHelp(true))
	attachReviewFlags(cmd, expectRequired, &dryRun, &expect, "Preview the tree and account without starting the job")
	return cmd
}

var treePendingExamples = map[string]string{
	"status":  "  grmps tree pending status",
	"release": "  grmps tree pending release --expect RECOVERY_HASH",
}

const treePendingReleaseHelp = "Release only after the job has succeeded, failed or been revoked, confirming with --expect and the recovery_hash from tree pending status. A failed job can leave partial changes, so inspect them first. If no job ID was recorded, check the server's jobs and pass --no-active-job; never use it while a job is still running."

func (a *app) treePendingCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "pending",
		Short: "Check or release a background tree job that blocks further writes",
	}
	for _, action := range []string{"status", "release"} {
		var expect string
		var noActive bool
		cmd := &cobra.Command{
			Use:     action,
			Short:   map[string]string{"status": "Show the background tree job that blocks writes, with its recovery hash", "release": "Unblock writes once the background tree job has ended"}[action],
			Example: treePendingExamples[action],
			Args:    cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return writeThen(a, cmd, func(ctx context.Context, runtime write.Runtime) (native.PendingStatus, error) {
					return native.PendingMutation(ctx, runtime, action, expect, noActive)
				}, func(value native.PendingStatus) error { return a.outputValue(cmd, value) })
			},
		}
		if action == "release" {
			cmd.Annotations = map[string]string{"write": "true"}
			cmd.Long = treePendingReleaseHelp
			cmd.Flags().Var(reviewHash{&expect}, "expect", "Required recovery_hash from pending status")
			requireFlags(cmd, "expect")
			cmd.Flags().BoolVar(&noActive, "no-active-job", false, "Confirm you checked the server and no job without a recorded ID is running")
		}
		group.AddCommand(cmd)
	}
	return group
}
