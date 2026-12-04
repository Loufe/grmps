package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/merge"
	"github.com/spf13/cobra"
)

type duplicateBatchResult struct {
	merge.DuplicateBatch
	Finding   string   `json:"finding"`
	MergeArgs []string `json:"merge_args,omitempty"`
}

func (result duplicateBatchResult) RenderText(p *output.Layout) {
	p.Fields(output.Field("Finding", result.Finding), output.Field("Survivor", result.Survivor.TextLabel()), output.Field("Record-change limit", result.MaxRecordChanges))
	if result.GroupRecordChanges != nil {
		p.Fields(output.Field("Full group record changes", *result.GroupRecordChanges))
	}
	if result.Preview != nil {
		result.Preview.RenderText(p)
		p.Line("After review, apply with grmps", strings.Join(result.MergeArgs, " "))
	}
	if len(result.Deferred) != 0 {
		p.Section("Deferred records", len(result.Deferred), func(p *output.Layout) {
			for _, item := range result.Deferred {
				p.Line(item.Record.TextLabel(), item.Reason)
			}
		})
	}
}

func (a *app) auditPlanDuplicatesCommand() *cobra.Command {
	var findingsFile, survivor string
	cmd := &cobra.Command{
		Use:     "plan-duplicates FINDING_ID --findings @FILE",
		Short:   "Preview one duplicate group subset within the record-change budget",
		Long:    "Use a saved duplicate finding from audit run. The planner rechecks the group and previews merges into one survivor, counting backlinks and duplicate notes against the record-change limit of 25 or your lower limit. It prefers pairs with fewer record changes and reports deferred records, including any merge that would discard a field. Review the subset and its merge command. Planning makes no Gramps changes.",
		Example: "  grmps audit plan-duplicates sha256:example --findings @audit.json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			findings, err := savedFindings(cmd, findingsFile)
			if err != nil {
				return err
			}
			options, err := duplicateFindingOptions(findings, args[0], survivor)
			if err != nil {
				return err
			}
			limit := a.limits.Tighten(planmodel.PlanLimits{MaxRecordChanges: merge.MaxDuplicateBatchChanges}).MaxRecordChanges
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				batch, err := merge.PlanDuplicateBatch(ctx, client, options, limit)
				if err != nil {
					return nil, err
				}
				result := duplicateBatchResult{DuplicateBatch: batch, Finding: args[0]}
				if batch.Preview != nil {
					result.MergeArgs = []string{options.Kind.Name, "merge-duplicates", "--group", strings.Join(batch.Group, ","), "--survivor", batch.Group[0], "--max-record-changes", fmt.Sprint(limit), "--expect", batch.Preview.ReviewHash, "--progress"}
				}
				return result, nil
			})
		},
	}
	fileFlag(cmd, &findingsFile, "findings", "Read a duplicate finding from audit run JSON in @FILE or @-")
	cmd.Flags().StringVar(&survivor, "survivor", "", "Select the surviving record by ID or handle")
	requireFlags(cmd, "findings")
	checkPlanLimits(cmd)
	return cmd
}

func duplicateFindingOptions(findings []audit.AuditFinding, id, survivor string) (merge.DuplicateOptions, error) {
	for _, finding := range findings {
		if finding.ID != id || len(finding.Records) == 0 {
			continue
		}
		kind, _ := resource.Find(finding.Records[0].Type)
		if rule, ok := audit.DuplicateRule(kind); ok && finding.Rule == rule {
			groups, labels, err := audit.SelectDuplicateGroups(kind, nil, findings, []string{id}, 0)
			options := merge.DuplicateOptions{Kind: kind, Groups: groups, Labels: labels}
			if survivor != "" {
				options.Survivors = []string{survivor}
			}
			return options, err
		}
		break
	}
	return merge.DuplicateOptions{}, fault.InvalidInput(fmt.Errorf("--findings has no duplicate finding %s", id))
}
