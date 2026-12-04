package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/audit/repair"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/write/reconcile"
	"github.com/spf13/cobra"
)

type auditLocatorPlanResult struct {
	audit.LocatorBatch
	Planned int    `json:"planned"`
	Plan    string `json:"plan,omitempty"`
}

func (r auditLocatorPlanResult) RenderText(p *output.Layout) {
	p.Fields(
		output.Field("Blank locators", r.Findings), output.Field("Eligible", r.Eligible),
		output.Field("Planned", r.Planned), output.Field("Pending", r.Pending),
		output.Field("Exceptions", len(r.Exceptions)), output.Field("Plan", r.Plan),
	)
	if r.Source != nil {
		p.Fields(output.Field("Planned source", r.Source.TextLabel()))
	}
	if len(r.Proposals) != 0 {
		p.Section("Proposals from linked notes", len(r.Proposals), func(p *output.Layout) {
			rows := make([][]string, 0, len(r.Proposals))
			for _, proposal := range r.Proposals {
				rows = append(rows, []string{proposal.Citation.TextLabel(), proposal.Page, proposal.Note.TextLabel(), proposal.URL})
			}
			p.Table([]string{"Citation", "Locator", "Note", "URL (unvisited)"}, rows)
		})
	}
	if len(r.Exceptions) != 0 {
		p.Section("Exceptions", len(r.Exceptions), func(p *output.Layout) {
			for _, exception := range r.Exceptions {
				p.Line(exception.Citation.TextLabel(), exception.Reason)
			}
		})
	}
}

const auditPlanLocatorsHelp = `Choose --all or supply --subject or --source. Transcribes supported record locators from linked source text and saves up to 25 blank-page edits from the first eligible source in one guarded plan. The command reports scope totals, exceptions and eligible citations outside the batch. It leaves populated locators alone, never visits evidence URLs and makes no Gramps changes. Review proposals and run reconcile check on the saved plan. When no proposals are eligible, the output path stays absent.`

func (a *app) auditPlanLocatorsCommand() *cobra.Command {
	var options auditRunOptions
	var path string
	var size int
	cmd := &cobra.Command{
		Use:     "plan-locators --output PLAN",
		Short:   "Save one guarded plan for blank citation locators",
		Long:    auditPlanLocatorsHelp,
		Example: "  grmps audit plan-locators --source S0001 --output locator-plan.json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := expandAuditScope(cmd, &options.AuditOptions); err != nil {
				return err
			}
			if options.AcceptedFile != "" {
				file, err := readAuditAcceptance(cmd.Context(), options.AcceptedFile, false)
				if err != nil {
					return err
				}
				options.Accepted = &file
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				batch, plan, err := repair.PlanLocators(ctx, client, options.AuditOptions, size, a.limits)
				if err != nil {
					return nil, err
				}
				result := auditLocatorPlanResult{LocatorBatch: batch, Planned: len(plan.Steps)}
				if result.Planned != 0 {
					if err := reconcile.Create(path, plan); err != nil {
						return nil, err
					}
					result.Plan = path
				}
				return result, nil
			})
		},
	}
	auditSelectionFlags(cmd, &options.AuditOptions)
	fileFlag(cmd, &options.AcceptedFile, "accepted", "Hide unchanged findings recorded in this audit accept file")
	savedFileFlag(cmd, &path, "output", "New private plan file (refuse overwrites)")
	intRangeFlag(cmd.Flags(), &size, "batch-size", audit.MaxLocatorBatch, 1, audit.MaxLocatorBatch, "must be between 1 and 25", "Maximum planned citation edits (1–25)")
	requireFlags(cmd, "output")
	checkPlanLimits(cmd)
	return cmd
}
