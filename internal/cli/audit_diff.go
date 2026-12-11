package cli

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/spf13/cobra"
)

func (a *app) auditDiffCommand() *cobra.Command {
	var beforePath, afterPath string
	cmd := &cobra.Command{
		Use:     "diff --before REPORT --after REPORT",
		Short:   "Compare findings from two saved audit runs",
		Long:    "Compare complete audit run JSON reports from the same tree, scope and rules. List findings that appeared, disappeared or changed in their details. This comparison reads local files and needs no Gramps connection.",
		Example: "  grmps audit diff --before earlier.json --after later.json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			before, err := readAuditReport(cmd.Context(), beforePath)
			if err != nil {
				return err
			}
			after, err := readAuditReport(cmd.Context(), afterPath)
			if err != nil {
				return err
			}
			diff, err := audit.CompareReports(before, after)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, diff)
		},
	}
	fileFlag(cmd, &beforePath, "before", "Complete earlier audit run JSON")
	fileFlag(cmd, &afterPath, "after", "Complete later audit run JSON")
	requireFlags(cmd, "before", "after")
	return cmd
}

func readAuditReport(ctx context.Context, path string) (audit.Report, error) {
	var report audit.Report
	data, err := fileinput.Read(ctx, path, fileinput.MaxBufferedInputBytes)
	if err != nil {
		return report, err
	}
	if err := jsoninput.DecodeStrict(data, &report); err != nil {
		return report, fault.InvalidInput(fmt.Errorf("audit report %s: %w", path, err))
	}
	return report, nil
}
