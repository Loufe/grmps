package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/settings"
	"github.com/spf13/cobra"
)

const personEstimateHelp = "Gramps estimates this from recorded dates and relatives, using its generation, sibling-age and maximum-age settings. The result is an estimate with Gramps' explanation, not a recorded fact."

const eventSpanHelp = "Uses Gramps date arithmetic, which handles partial dates, ranges and other calendars. An empty result means Gramps could not calculate a span."

var calculationExamples = map[string]string{
	"span":            "  grmps events span E0001 E0002",
	"living":          "  grmps people living I0001",
	"estimated-dates": "  grmps people estimated-dates I0001",
}

func (a *app) nativeCalculationCommand(mode string) *cobra.Command {
	use, path, short := mode+" ID|HANDLE", "/api/living/{handle}", "Estimate whether a person is still living"
	args := cobra.ExactArgs(1)
	long := personEstimateHelp
	if mode == "estimated-dates" {
		path, short = "/api/living/{handle}/dates", "Estimate a person's birth and death dates"
	}
	if mode == "span" {
		use, path, short, args = "span FROM_ID|HANDLE TO_ID|HANDLE", "/api/events/{handle1}/span/{handle2}", "Calculate the time between two events", cobra.ExactArgs(2)
		long = eventSpanHelp
	}
	cmd := &cobra.Command{
		Use:     use,
		Short:   short,
		Long:    long,
		Example: calculationExamples[mode],
		Args:    args,
	}
	native := attachNativeOptions(cmd, path, "get", nil)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options, err := native.values(cmd)
		if err != nil {
			return err
		}
		return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
			result, raw, err := endpoint.NativeCalculation(ctx, client, mode, args, options)
			if a.raw {
				return raw, err
			}
			return result, err
		})
	}
	return cmd
}

const statisticsHelp = "Shows Gramps' summary facts, such as the most common surnames and the oldest people, each listing at most --rank people or values. --person-filter applies a person filter centered on --for-person. Only records your account can see are counted, after --exclude-private and --living."

const statisticsExample = "  grmps statistics\n  grmps statistics --person-filter Ancestors --for-person I0001"

func (a *app) statisticsCommand() *cobra.Command {
	var anchor string
	cmd := &cobra.Command{
		Use:     "statistics",
		Short:   "Show tree statistics, optionally for people matching a filter",
		Long:    statisticsHelp,
		Example: statisticsExample,
		Args:    cobra.NoArgs,
	}
	native := attachNativeOptions(cmd, "/api/facts/", "get", []string{"gramps_id", "handle"})
	cmd.Flags().StringVar(&anchor, "for-person", "", "Anchor person ID or handle for --person-filter")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		options, err := native.values(cmd)
		if err != nil {
			return err
		}
		if err := endpoint.ValidateFactsSelection(anchor, options); err != nil {
			return fault.InvalidInput(err)
		}
		return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
			result, raw, err := endpoint.NativeFacts(ctx, client, anchor, options)
			if a.raw {
				return resource.Objects(raw), err
			}
			return result, err
		})
	}
	return cmd
}

const researcherGetExample = "  grmps researcher get"

const researcherEditHelp = "Give the fields to change as JSON with --input; an empty string clears a field and other fields are kept. Preview with --dry-run, then confirm with --expect REVIEW_HASH."

const researcherEditExample = "  grmps researcher edit --input '{\"name\":\"Alex Jordan\",\"email\":\"alex@example.org\"}' --dry-run"

func (a *app) researcherCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "researcher",
		Short: "Show and edit the tree's researcher contact details",
	}
	group.AddCommand(&cobra.Command{
		Use:     "get",
		Short:   "Show the researcher's name and contact details",
		Example: researcherGetExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return endpoint.Researcher(ctx, client)
			})
		},
	})
	var options settings.ResearcherOptions
	var input string
	cmd := &cobra.Command{
		Use:         "edit",
		Short:       "Edit the researcher's name and contact details",
		Long:        researcherEditHelp,
		Example:     researcherEditExample,
		Annotations: map[string]string{"write": "true"},
		Args:        cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var err error
			if options.Patch, err = decodeFlag[resource.Object](cmd, "input", input); err != nil {
				return err
			}
			if err := endpoint.ValidateResearcherPatch(options.Patch); err != nil {
				return fault.InvalidInput(err)
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return settings.EditResearcher(ctx, runtime, options)
			})
		},
	}
	inputFlag(cmd, &input, "input", "Supplied researcher string fields as JSON, @FILE or @-")
	requireFlags(cmd, "input")
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview the changes without writing")
	group.AddCommand(cmd)
	return group
}
