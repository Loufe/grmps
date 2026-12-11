package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/review"
	"github.com/spf13/cobra"
)

const peopleReviewHelp = "Show one compact digest per person: names, their own and family events, families, note excerpts, open tasks and audit findings. Citations counts distinct citations by what they support: person (the record, names, attributes and other fields besides event references), events (every listed event and its references), parentage (parent families and child links) and families (their own). --audit=false skips the audit. Use audit repair for supported fixes and audit task for follow-up. See grmps help input for @FILE lists."

const peopleReviewExample = "  grmps people review I0001\n  grmps people review I0001 I0002 --audit=false"

func (a *app) peopleReviewCommand() *cobra.Command {
	options := review.PeopleOptions{Audit: true}
	cmd := &cobra.Command{
		Use:     "review ID|HANDLE|@FILE...",
		Short:   "Summarize people's names, events, families, notes, open tasks and audit findings",
		Long:    peopleReviewHelp,
		Example: peopleReviewExample,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			refs, err := expandReferences(cmd, args)
			if err != nil {
				return err
			}
			options.Refs = refs
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return review.People(ctx, client, options)
			})
		},
	}
	cmd.Flags().BoolVar(&options.Audit, "audit", true, "Include person-scoped audit findings")
	cmd.Flags().BoolVar(&options.Summary, "summary", false, "Omit audit findings; retain profile details, counts and scope metadata")
	countLimitFlag(cmd, &options.Limit, "Maximum selected profiles to read; 0 reads all, with explicit completeness")
	cmd.Flags().BoolVar(&options.NativeDates, "native-dates", false, "Add each event's stored Gramps date object as date_native")
	return cmd
}
