package cli

import (
	"context"
	"fmt"
	"net/url"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

type reportOptions struct {
	artifact artifactOptions
	options  resource.Object
	locale   string
}

const reportListExample = "  grmps report list"

const reportOptionsExample = "  grmps report options ancestor_report"

const reportGenerateHelp = "Find the report ID and its options with report list and report options. Option values are strings, given as --option KEY=VALUE or --options JSON; --option off=FORMAT picks an output format the report offers. Without --output the job ID is returned; with --output the command waits and saves the file, which can be downloaded only once."

const reportGenerateExample = "  grmps report generate ancestor_report --option pid=I0001 --option off=pdf --output ancestors.pdf"

func (a *app) reportCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Find Gramps reports, inspect their options and generate them",
	}
	var help bool
	list := &cobra.Command{
		Use:     "list",
		Short:   "List the installed reports and their default options",
		Example: reportListExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.get(cmd, "reports/", url.Values{"include_help": {fmt.Sprint(help)}})
		},
	}
	list.Flags().BoolVar(&help, "include-help", false, "Include option descriptions and choices for every report")
	discover := &cobra.Command{
		Use:     "options ID",
		Short:   "Show a report's options, defaults and choices",
		Example: reportOptionsExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := endpoint.ArtifactID(args[0]); err != nil {
				return fault.InvalidInput(err)
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return endpoint.ReportProfile(ctx, client, args[0])
			})
		},
	}
	var options reportOptions
	optionFlags := nativeOptions{textValues: true}
	generate := &cobra.Command{
		Use:     "generate ID",
		Short:   "Generate a report and optionally download it",
		Long:    reportGenerateHelp,
		Example: reportGenerateExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.artifact.Kind, options.artifact.ID = "reports", args[0]
			var err error
			if options.options, err = optionFlags.values(cmd); err != nil {
				return err
			}
			if err := options.artifact.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			if err := endpoint.ValidateReportOptions(options.options); err != nil {
				return fault.InvalidInput(err)
			}
			// Synchronous generation and downloads share the artifact time limit.
			return runDelivery(a, cmd, options.artifact.output, options.artifact.MaxWait, func(ctx context.Context, client *gramps.Client, claim deliverFunc) (*endpoint.ArtifactResult, error) {
				return endpoint.Artifact(ctx, client, options.artifact.ArtifactOptions, func(ctx context.Context) (url.Values, error) {
					return endpoint.ReportQuery(ctx, client, options.artifact.ID, options.options, options.locale)
				}, claim)
			})
		},
	}
	inputFlag(generate, &optionFlags.input, "options", "String-valued option object, @FILE or @-")
	generate.Flags().StringArrayVar(&optionFlags.assignments, "option", nil, "Set KEY=VALUE string option (repeatable; last wins)")
	generate.Flags().StringVar(&options.locale, "locale", "", "Report language code")
	artifactFlags(generate, &options.artifact)
	cmd.AddCommand(list, discover, generate)
	return cmd
}
