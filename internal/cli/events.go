package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

// eventLinkFlags owns human conveniences; native workflow inputs stay exact.
type eventLinkFlags struct {
	To            []string
	Role, Primary string
}

func eventRoleName(value string) string {
	for _, known := range []string{"Primary", "Family", "Witness", "Celebrant", "Informant", "Aide", "Unknown"} {
		if strings.EqualFold(value, known) {
			return known
		}
	}
	return value
}

func (o eventLinkFlags) resolve(cmd *cobra.Command) (write.EventLinks, error) {
	if o.Primary != "" && len(o.To) == 0 {
		return nil, fault.InvalidInput(errors.New("--primary requires a person subject"))
	}
	links := make(write.EventLinks, 0, len(o.To))
	for _, subject := range o.To {
		var input resource.Object
		if cmd.Flags().Changed("role") {
			input = resource.Object{"role": eventRoleName(o.Role)}
		}
		links = append(links, planmodel.EventLinkInput{To: subject, Input: input, Primary: o.Primary})
	}
	return links, links.Validate()
}

func attachEventFlags(cmd *cobra.Command, options *eventLinkFlags, subjects bool) {
	if subjects {
		cmd.Flags().StringArrayVar(&options.To, "to", nil, "Subject as person:ID or family:ID (repeatable)")
	}
	cmd.Flags().StringVar(&options.Role, "role", "", "Event role (default Primary for people, existing role or Family for families)")
	enumFlag(cmd, &options.Primary, "primary", "", "Main event to select for person subjects, preserving alternate events", []string{"birth", "death"})
}

const eventAttachHelp = "Link an existing event. An attachment keeps the existing links. Select a role when a family already links the event in several roles. --primary birth or death also makes it the person's main birth or death event; other events of that type stay linked. With --primary, a person's link to the event with the Unknown role, as clear-primary leaves it, becomes Primary, keeping its citations and notes."

const eventAttachExample = "  grmps events attach E0001 --to person:I0001 --role Witness --dry-run"

const peopleAttachEventExample = "  grmps people attach-event I0001 --event E0001 --primary birth --dry-run"

func (a *app) eventAttachCommand(person bool) *cobra.Command {
	var options write.EventAttach
	var links eventLinkFlags
	use, short, example := "attach GRAMPS_ID|HANDLE --to TYPE:ID", "Attach an existing event to people or families", eventAttachExample
	if person {
		use, short, example = "attach-event GRAMPS_ID|HANDLE --event EVENT_ID|HANDLE", "Attach an event and optionally make it the person's main birth or death", peopleAttachEventExample
	}
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         use,
		Short:       short,
		Example:     example,
		Long:        eventAttachHelp,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if person {
				links.To = []string{"person:" + args[0]}
			} else {
				options.Event = args[0]
			}
			eventLinks, err := links.resolve(cmd)
			if err != nil {
				return err
			}
			options.Links = eventLinks
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.AttachEvent(ctx, options)
			}, linkedSummary)
		},
	}
	attachEventFlags(cmd, &links, !person)
	if person {
		cmd.Flags().StringVar(&options.Event, "event", "", "Event ID or handle to attach")
	}
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview event references and primary selections without writing")
	return cmd
}
