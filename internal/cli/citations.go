package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const citationAttachHelp = "Add an existing citation to records without changing anything else. --to TYPE:ID cites the record itself; add a path such as /primary_name.citation_list to cite part of it. Attaching twice changes nothing."

const citationAttachExample = "  grmps citations attach C0012 --to event:E0004\n  grmps citations attach C0012 --to person:I0001/primary_name.citation_list --dry-run"

const citationDetachHelp = "Remove the citation from the records' own citations, or from the evidence list a path such as /primary_name.citation_list names; the citation itself is kept. Detaching a citation that is not there changes nothing."

const citationDetachExample = "  grmps citations detach C0012 --from event:E0004 --dry-run"

func (a *app) citationAttachCommand(detach bool) *cobra.Command {
	options := write.CitationAttach{Detach: detach}
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "attach GRAMPS_ID|HANDLE --to TYPE:ID[/PATH]",
		Short:       "Attach an existing citation to records or their named evidence lists",
		Long:        citationAttachHelp,
		Example:     citationAttachExample,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref = args[0]
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.AttachCitation(ctx, options)
			}, func(result write.MutationResult) output.Text { return citationAttachSummary(result, detach) })
		},
	}
	flag, usage := "to", "Subject as TYPE:ID[/PATH] (repeatable; defaults to citation_list)"
	if detach {
		cmd.Use, cmd.Short = "detach GRAMPS_ID|HANDLE --from TYPE:ID[/PATH]", "Detach a citation from records or their named evidence lists, keeping the citation"
		cmd.Long = citationDetachHelp
		cmd.Example = citationDetachExample
		flag = "from"
	}
	cmd.Flags().StringArrayVar(&options.To, flag, nil, usage)
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview every change without writing")
	return cmd
}

// citationAttachSummary identifies the citation and the subjects it was
// attached to or detached from.
func citationAttachSummary(result write.MutationResult, detach bool) output.Text {
	value := summaryOf(result)
	if detach {
		value.Detached, value.detachedRecords = write.SubjectReferences(result.Linked), result.Linked
	} else {
		value.Linked, value.linkedRecords = write.SubjectReferences(result.Linked), result.Linked
	}
	return value
}
