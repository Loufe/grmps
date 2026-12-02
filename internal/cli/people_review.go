package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/review"
	"github.com/spf13/cobra"
)

type peopleReviewOptions struct {
	refs         []string
	audit        bool
	acceptedFile string
	summary      bool
	limit        int
	nativeDates  bool
}

func (o peopleReviewOptions) workflowOptions() review.PeopleOptions {
	return review.PeopleOptions{Refs: o.refs, Audit: o.audit, Summary: o.summary, Limit: o.limit, NativeDates: o.nativeDates}
}

// validate checks the workflow options before the acceptance file is read;
// an empty acceptance stands in for the file that will be.
func (o peopleReviewOptions) validate() error {
	input := o.workflowOptions()
	if o.acceptedFile != "" {
		input.Accepted = &audit.AuditAcceptance{}
	}
	return input.Validate()
}

const peopleReviewHelp = "Show one compact digest per person: names, their own and family events, families, note excerpts, open tasks and audit findings. Citations counts distinct citations by what they support: person (the record, names, attributes and other fields besides event references), events (every listed event and its references), parentage (parent families and child links) and families (their own). --audit=false skips the audit. audit repair supports only event-place-empty and media-metadata-review; audit task records follow-up work. See grmps help input for @FILE lists."

const peopleReviewExample = "  grmps people review I0001\n  grmps people review I0001 I0002 --audit=false"

func (a *app) peopleReviewCommand() *cobra.Command {
	options := peopleReviewOptions{audit: true}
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
			options.refs = refs
			if err := options.validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runPeopleReview(ctx, client, options)
			})
		},
	}
	cmd.Flags().BoolVar(&options.audit, "audit", true, "Include person-scoped audit findings")
	fileFlag(cmd, &options.acceptedFile, "accepted", "Hide findings recorded with audit accept while their records are unchanged")
	cmd.Flags().BoolVar(&options.summary, "summary", false, "Omit audit findings; retain profile details, counts and scope metadata")
	countLimitFlag(cmd, &options.limit, "Maximum selected profiles to read; 0 reads all, with explicit completeness")
	cmd.Flags().BoolVar(&options.nativeDates, "native-dates", false, "Add each event's stored Gramps date object as date_native")
	return cmd
}

func runPeopleReview(ctx context.Context, client *gramps.Client, options peopleReviewOptions) (review.PeopleResult, error) {
	if err := options.validate(); err != nil {
		return review.PeopleResult{}, err
	}
	input := options.workflowOptions()
	if options.acceptedFile != "" {
		accepted, err := readAuditAcceptance(ctx, options.acceptedFile, false)
		if err != nil {
			return review.PeopleResult{}, err
		}
		input.Accepted = &accepted
	}
	return review.People(ctx, client, input)
}
