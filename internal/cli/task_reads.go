package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/review"
)

// validateTaskList rejects invalid filters before any server read.
func validateTaskList(o resource.TaskListOptions) error {
	if err := o.Paging.Validate(); err != nil {
		return err
	}
	for _, subject := range o.Subjects {
		if _, _, err := resource.EvidenceSubject(resource.Notes, subject); err != nil {
			return fault.InvalidInput(err)
		}
	}
	return nil
}

const taskListHelp = "Done tasks are left out unless you pass --include-done or --status Done. --subject lists the tasks about a record."

const taskListExample = "  grmps tasks list --all\n  grmps tasks list --subject person:I0001 --include-done"

func (a *app) taskListCommand() *cobra.Command {
	var options resource.TaskListOptions
	var paging pageFlags
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List research tasks, highest priority first",
		Long:    taskListHelp,
		Example: taskListExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			options.Records, options.Paging = a.raw, paging.Paging
			if err := validateTaskList(options); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				result, err := resource.ListTasks(ctx, client, options)
				page := collectionEnvelope(result, options.Paging.All)
				if options.Records {
					return page, err
				}
				return taskPage{Page: page}, err
			})
		},
	}
	paging.attach(cmd, "tasks", true)
	cmd.Flags().BoolVar(&options.IncludeDone, "include-done", false, "Include finished tasks; independent of pagination")
	enumArrayFlag(cmd, &options.Statuses, "status", "Status (repeatable alternatives)", resource.TaskStatuses())
	enumFlag(cmd, &options.Priority, "priority", "", "Filter by priority", resource.TaskPriorities())
	cmd.Flags().StringArrayVar(&options.Subjects, "subject", nil, "Match any concerned TYPE:ID or TYPE:HANDLE (repeatable)")
	return cmd
}

func taskReadExample(name string) string {
	return "  grmps tasks " + name + " S0042"
}

func (a *app) taskReadCommand(show bool) *cobra.Command {
	name, short := "get", "Fetch a task's complete source record"
	if show {
		name, short = "show", "Show a task's descriptions, subjects, status and priority"
	}
	cmd := &cobra.Command{
		Use:     name + " ID|HANDLE",
		Short:   short,
		Example: taskReadExample(name),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				return review.Task(ctx, client, args[0], show, a.raw)
			})
		},
	}
	return cmd
}

// taskPage lists the rendered task headers rather than the stored source records.
type taskPage struct{ resource.Page[resource.Object] }

func (v taskPage) WriteText(w io.Writer) error {
	p := output.NewText(w)
	more := "use --all to read all matching tasks"
	if v.NextPage != nil {
		more = fmt.Sprintf("use --page %d or --all to read more", *v.NextPage)
	}
	resource.TaskRows(p, v.Listing, "Tasks", more)
	return p.Err()
}
