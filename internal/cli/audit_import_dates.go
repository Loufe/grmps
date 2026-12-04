package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/spf13/cobra"
)

func (a *app) auditPlanImportDatesCommand() *cobra.Command {
	options := auditRunOptions{}
	cmd := &cobra.Command{
		Use:         "plan-import-dates",
		Short:       "Plan bounded batches of redundant import-date notes",
		Long:        "Choose --all, --subject or --source. Read original-date notes and their backlinks, report exceptions, and group redundant notes into batches of at most 25 record changes. --max-record-changes can lower the per-batch limit. Save the JSON with --save. Use the saved file and the batch's finding IDs to preview one batch with notes delete. Planning makes no Gramps changes.",
		Example:     "  grmps audit plan-import-dates --all --save import-dates.json\n  grmps notes delete --findings @import-dates.json --finding sha256:... --dry-run",
		Annotations: map[string]string{"limits": "true"},
		Args:        cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := options.expand(cmd); err != nil {
				return err
			}
			limit := a.limits.Tighten(planmodel.PlanLimits{MaxRecordChanges: audit.MaxImportDateBatchChanges}).MaxRecordChanges
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return audit.NewReader(client).PlanImportDates(ctx, options.AuditOptions, limit)
			})
		},
	}
	auditSelectionFlags(cmd, &options.AuditOptions)
	fileFlag(cmd, &options.AcceptedFile, "accepted", "Hide findings recorded in this audit accept file while their records are unchanged")
	return cmd
}
