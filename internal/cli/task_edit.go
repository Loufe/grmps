package cli

import (
	"context"
	"io"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const taskEditHelp = "Change only what you supply. --subject replaces the records the task concerns and --clear-subjects removes them all; choose --description-note when the task has several To Do notes. Preview with --dry-run."

const taskEditExample = "  grmps tasks edit S0042 --status Done\n  grmps tasks edit S0042 --subject person:I0001 --priority high --dry-run"

func (a *app) taskEditCommand() *cobra.Command {
	var options write.TaskEdit
	var title, text string
	var subjects []string
	var clearSubjects bool
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "edit GRAMPS_ID|HANDLE",
		Short:       "Edit a task's title, description, subjects, status or priority",
		Long:        taskEditHelp,
		Example:     taskEditExample,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref = args[0]
			if cmd.Flags().Changed("title") {
				options.Title = &title
			}
			if cmd.Flags().Changed("text") {
				body, err := readInput(cmd, text)
				if err != nil {
					return err
				}
				description := string(body)
				options.Text = &description
			}
			if cmd.Flags().Changed("subject") || clearSubjects {
				options.Subjects = &subjects
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.EditTask(ctx, options)
			}, taskSummary)
		},
	}
	enumFlag(cmd, &options.Status, "status", "", "", resource.TaskStatuses())
	enumFlag(cmd, &options.Priority, "priority", "", "", resource.TaskPriorities())
	cmd.Flags().StringVar(&title, "title", "", "Task title")
	inputFlag(cmd, &text, "text", "Description text, @FILE or @- for stdin")
	cmd.Flags().StringArrayVar(&subjects, "subject", nil, "Replace subjects with TYPE:ID (repeatable)")
	cmd.Flags().BoolVar(&clearSubjects, "clear-subjects", false, "Remove all subject links")
	cmd.MarkFlagsMutuallyExclusive("subject", "clear-subjects")
	cmd.Flags().StringVar(&options.DescriptionNote, "description-note", "", "To Do note ID or handle when ambiguous")
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview field changes without writing")
	return cmd
}

func taskSummary(result write.MutationResult) output.Text {
	return resource.TaskSummaryText{Summary: resource.TaskSummary(result.Record)}
}

// createdTask is a new task's summary and the records it concerns.
type createdTask struct {
	Summary  resource.Object `json:",embed"`
	Subjects []string        `json:"subjects"`
	targets  []write.Subject
}

func (r createdTask) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(resource.TaskSummaryText{Summary: r.Summary})
	write.RenderLinkedSubjects(p, "Subjects", r.targets)
	return p.Err()
}

// createdTaskSummary also lists the records a new task concerns.
func createdTaskSummary(result write.MutationResult) output.Text {
	return createdTask{Summary: resource.TaskSummary(result.Record), Subjects: write.SubjectReferences(result.Linked), targets: result.Linked}
}
