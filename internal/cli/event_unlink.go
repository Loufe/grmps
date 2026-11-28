package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const eventDetachHelp = "Removes the link with the given --role (Primary by default), or every link with --all-roles; the event itself is kept. Removing a person's main birth or death event needs --clear-primary, and no other event is promoted in its place."

var eventDetachExamples = map[bool]string{
	true:  "  grmps people detach-event I0001 --event E0001 --clear-primary --dry-run",
	false: "  grmps events detach E0001 --from person:I0001 --dry-run",
}

func (a *app) eventDetachCommand(person bool) *cobra.Command {
	options := write.EventUnlinkOptions{}
	use := "detach EVENT_ID|HANDLE --from TYPE:ID"
	if person {
		use = "detach-event PERSON_ID|HANDLE --event EVENT_ID|HANDLE"
	}
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         use,
		Short:       map[bool]string{true: "Detach an event from a person, keeping the event", false: "Detach an event from people or families, keeping the event"}[person],
		Long:        eventDetachHelp,
		Example:     eventDetachExamples[person],
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if person {
				options.From = []string{"person:" + args[0]}
			} else {
				options.Event = args[0]
			}
			return a.executeEventUnlink(cmd, options)
		},
	}
	if person {
		cmd.Flags().StringVar(&options.Event, "event", "", "Event ID or handle to detach")
	} else {
		cmd.Flags().StringArrayVar(&options.From, "from", nil, "Subject as person:ID or family:ID (repeatable)")
	}
	cmd.Flags().StringVar(&options.Role, "role", "Primary", "Remove the event reference with this role, preserving other roles")
	cmd.Flags().BoolVar(&options.AllRoles, "all-roles", false, "Remove every role/reference to this event on the selected subjects")
	cmd.MarkFlagsMutuallyExclusive("all-roles", "role")
	cmd.Flags().BoolVar(&options.ClearPrimary, "clear-primary", false, "Clear a removed primary selection and demote remaining vital Primary roles to Unknown")
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview removed references and adjusted primary indexes without writing")
	return cmd
}

const clearPrimaryHelp = "Events of that type stay linked, but their Primary role becomes Unknown so Gramps does not choose another main event automatically."

const clearPrimaryExample = "  grmps people clear-primary I0001 --primary birth --dry-run"

func (a *app) clearPrimaryCommand() *cobra.Command {
	options := write.EventUnlinkOptions{}
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "clear-primary PERSON_ID|HANDLE --primary birth|death|both",
		Short:       "Unset a person's main birth or death event without unlinking any events",
		Long:        clearPrimaryHelp,
		Example:     clearPrimaryExample,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.From = []string{"person:" + args[0]}
			return a.executeEventUnlink(cmd, options)
		},
	}
	enumFlag(cmd, &options.Primary, "primary", "", "Selection to clear", []string{"birth", "death", "both"})
	requireFlags(cmd, "primary")
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview cleared indexes and vital role changes without writing")
	return cmd
}

func (a *app) executeEventUnlink(cmd *cobra.Command, options write.EventUnlinkOptions) error {
	options.Role = eventRoleName(options.Role)
	if err := options.Validate(); err != nil {
		return err
	}
	return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
		return runtime.UnlinkEvent(ctx, options)
	})
}
