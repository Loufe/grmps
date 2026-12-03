package cli

import (
	"context"
	"strings"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

func (a *app) taskCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tasks",
		Short: "Track open research questions as Gramps Web tasks",
	}
	cmd.AddCommand(a.taskCreateCommand(), a.taskListCommand(), a.taskEditCommand(), a.taskDeleteCommand(), a.taskReadCommand(false), a.taskReadCommand(true))
	return cmd
}

const taskCreateHelp = "Create an open task. First use tasks list to find open tasks about the relevant records. Read them with tasks show and extend a match with tasks edit. The description becomes a To Do note on the task and its subjects."

const taskCreateExample = "  grmps tasks create \"Find Maria Sample's baptism\" --subject person:I0012 \\\n    --text \"Check Sampletown diocesan registers 1880-1885; next: request film\""

func (a *app) taskCreateCommand() *cobra.Command {
	var options write.TaskCreate
	var subjects []string
	var text string
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "create TITLE --text TEXT|@FILE|@-",
		Short:       "Create an open task and attach its description to the records it concerns",
		Long:        taskCreateHelp,
		Example:     taskCreateExample,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			title := strings.TrimSpace(args[0])
			body, err := readInput(cmd, text)
			if err != nil {
				return err
			}
			description := string(body)
			options.Title, options.Text, options.Subjects = &title, &description, &subjects
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.CreateTask(ctx, options)
			}, createdTaskSummary)
		},
	}
	cmd.Flags().StringArrayVar(&subjects, "subject", nil, "Record the task concerns, as TYPE:ID (repeatable)")
	inputFlag(cmd, &text, "text", "Description and next step, @FILE, or @- to read stdin")
	enumFlag(cmd, &options.Priority, "priority", "medium", "", resource.TaskPriorities())
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview field changes and intended links without writing")
	requireFlags(cmd, "text")
	return cmd
}

const taskDeleteExample = "  grmps tasks delete S0042 --dry-run\n  grmps tasks delete S0042 --expect REVIEW_HASH"

const taskDeleteHelp = "Deletes only the task records; their \"To Do\" description notes stay on the records they concern, so edit or delete those notes separately. " + deleteHelp

func (a *app) taskDeleteCommand() *cobra.Command {
	return a.guardedDeleteCommand(resource.Sources, &cobra.Command{
		Short:   "Delete tasks",
		Long:    taskDeleteHelp,
		Example: taskDeleteExample,
	}, resource.CheckTasks)
}
