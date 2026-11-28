package cli

import (
	"context"
	"errors"

	"github.com/spf13/cobra"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/review"
)

// validateTaskList rejects invalid filters before any server read.
func validateTaskList(o resource.TaskListOptions) error {
	if o.All && o.Page != 1 {
		return fault.InvalidInput(errors.New("--all reads from page 1; remove the page override"))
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
	options := resource.TaskListOptions{Page: 1, PageSize: defaultPageSize}
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List research tasks, highest priority first",
		Long:    taskListHelp,
		Example: taskListExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			options.Records = a.raw
			if err := validateTaskList(options); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				result, err := resource.ListTasks(ctx, client, options)
				return collectionEnvelope(result, options.All), err
			})
		},
	}
	cmd.Flags().BoolVar(&options.All, "all", false, "Return all matching tasks from page 1")
	cmd.Flags().BoolVar(&options.IncludeDone, "include-done", false, "Include finished tasks; independent of pagination")
	enumArrayFlag(cmd, &options.Statuses, "status", "Status (repeatable alternatives)", resource.TaskStatuses())
	enumFlag(cmd, &options.Priority, "priority", "", "Filter by priority", resource.TaskPriorities())
	cmd.Flags().StringArrayVar(&options.Subjects, "subject", nil, "Match any concerned TYPE:ID or TYPE:HANDLE (repeatable)")
	positiveIntFlag(cmd, &options.Page, "page", 1, "Matching-task page number")
	positiveIntFlag(cmd, &options.PageSize, "page-size", defaultPageSize, "Matching tasks per output page")
	cmd.MarkFlagsMutuallyExclusive("all", "page")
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
