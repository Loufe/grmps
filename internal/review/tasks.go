package review

import (
	"context"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

// TaskView is a task's descriptions, followed by the task's summary, or with records its stored record under record.
type TaskView struct {
	Record       resource.Object   `json:"record,omitzero"`
	Descriptions []TaskDescription `json:"descriptions"`
	Summary      resource.Object   `json:",embed"`
}

// TaskDescription is a task's description note and the records it concerns.
type TaskDescription struct {
	Note     resource.Object `json:"note"`
	Subjects []taskSubject   `json:"subjects"`
}

// taskSubject is a record a task concerns and its summary, kept under a key of
// its own because a summary's type is the record's own, such as an event's.
type taskSubject struct {
	resource.RecordRef
	Summary resource.Object `json:"summary"`
	title   string
}

func newTaskSubject(kind resource.Type, record resource.Object) taskSubject {
	return taskSubject{resource.RefOf(kind, record), kind.Summary().Detail(record), kind.Title(record)}
}

// Task gets a native task and optionally includes its descriptions and their subjects.
func Task(ctx context.Context, client *gramps.Client, ref string, show, records bool) (output.Text, error) {
	lookup := resource.NewLookup(client)
	task, err := resource.FindTask(ctx, lookup, ref)
	if err != nil {
		return nil, err
	}
	if !show {
		return task, nil
	}
	value := TaskView{Summary: resource.TaskSummary(task), Descriptions: []TaskDescription{}}
	if records {
		value.Record, value.Summary = task, nil
	}
	notes, err := resource.TaskDescriptions(ctx, lookup, task)
	if err != nil {
		return nil, err
	}
	for _, note := range notes {
		refs, err := resource.DescriptionSubjects(ctx, lookup, task, note)
		if err != nil {
			return nil, err
		}
		subjects := []taskSubject{}
		for _, ref := range refs {
			record, err := lookup.ByHandle(ctx, ref.Type, ref.Handle)
			if err != nil {
				return nil, err
			}
			subjects = append(subjects, newTaskSubject(ref.Type, record))
		}
		value.Descriptions = append(value.Descriptions, TaskDescription{Note: note, Subjects: subjects})
	}
	return value, nil
}

// personTasks lists unfinished tasks whose To Do description note is linked
// from the person, highest priority first.
func personTasks(ctx context.Context, lookup *resource.Lookup, person resource.Object, tasks []resource.Object) ([]resource.Object, error) {
	wanted := map[string]bool{}
	for _, handle := range resource.HandleValues(person, "note_list") {
		wanted[handle] = true
	}
	rows := []resource.Object{}
	for _, task := range tasks {
		matched, err := resource.SharesToDoNote(ctx, lookup, task, wanted)
		if err != nil {
			return nil, err
		}
		if matched {
			rows = append(rows, resource.TaskSummary(task))
		}
	}
	slices.SortStableFunc(rows, resource.CompareTaskPriority)
	return rows, nil
}
