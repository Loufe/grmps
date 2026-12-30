package cli

import (
	"context"
	"errors"

	"github.com/Loufe/grmps/internal/fault"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/write/reconcile"
	"github.com/spf13/cobra"
)

func (a *app) reconcileVerifyCommand() *cobra.Command {
	var evidence, rehash bool
	cmd := pathArgument(&cobra.Command{
		Use:     "verify PLAN --evidence",
		Example: "  grmps reconcile verify plan.json --evidence",
		Short:   "Verify a completed plan and its evidence against fresh tree records",
		Long:    "Checks saved record results, reciprocal family links, and linked evidence. Uploads use the historical digest receipt when live file identity still matches. Use --rehash to download and hash uploaded originals again. Image and PDF checks look for a transcription marked as checked. Review text and coverage visually. After recovery, native_diff_complete=false means saved records can be checked but other transaction effects need history review. Incomplete plans and plans containing merges cannot be verified here.",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !evidence {
				return fault.InvalidInput(errors.New("--evidence is required"))
			}
			plan, err := reconcile.Load(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := a.env.Scope.scopeImportPlan(&plan); err != nil {
				return err
			}
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return reconcile.VerifyEvidence(ctx, client, plan, args[0], rehash)
			})
		},
	}, 0, completeFile)
	cmd.Flags().BoolVar(&evidence, "evidence", false, "Check linked evidence and report metadata and transcription presence")
	cmd.Flags().BoolVar(&rehash, "rehash", false, "Verify uploaded server bytes against the saved SHA-256 and size")
	requireFlags(cmd, "evidence")
	return cmd
}
