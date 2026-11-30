package resource

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
)

// TaskTag identifies a task source in Gramps Web, with Status and Priority
// attributes and a "To Do" note holding its description.
// See https://www.grampsweb.org/user-guide/tasks/.
const TaskTag = "ToDo"

func TaskStatuses() []string { return []string{"Open", "In Progress", "Blocked", "Done"} }

// Priorities use the Gramps desktop values.
var taskPriorities = []struct{ name, value string }{{"high", "1"}, {"medium", "5"}, {"low", "9"}}

// TaskPriorities returns the names accepted by task priority conversion.
func TaskPriorities() []string {
	names := make([]string, len(taskPriorities))
	for i, priority := range taskPriorities {
		names[i] = priority.name
	}
	return names
}

// FindTask fetches a source and confirms it carries the task tag.
func FindTask(ctx context.Context, lookup *Lookup, ref string) (Object, error) {
	task, err := lookup.Find(ctx, Sources, ref)
	if err != nil {
		return nil, err
	}
	tagRecord, err := lookup.TagByName(ctx, TaskTag)
	if err != nil {
		return nil, err
	}
	tag := tagRecord.Str("handle")
	tags, _ := task["tag_list"].([]any)
	if tag == "" || !slices.Contains(tags, any(tag)) {
		return nil, fmt.Errorf("source %s is not a task: it lacks the %s tag", ref, TaskTag)
	}
	return task, nil
}

// CheckTasks confirms that every selected source is a task, in selection order.
func CheckTasks(ctx context.Context, client *gramps.Client, refs []string) error {
	lookup := NewLookup(client)
	for _, ref := range refs {
		if _, err := FindTask(ctx, lookup, ref); err != nil {
			return err
		}
	}
	return nil
}

// ReadUnfinishedTaskHeaders returns projected headers for native tasks
// whose status is anything other than Done, in native listing order.
func ReadUnfinishedTaskHeaders(ctx context.Context, client *gramps.Client) ([]Object, error) {
	headers, err := readTaskHeaders(ctx, client, "handle,gramps_id,title,attribute_list,note_list")
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(headers, func(header Object) bool {
		return AttributeValue(header, "Status") == "Done"
	}), nil
}

// readTaskHeaders reads every native ToDo-tagged task source exhaustively.
// keys selects returned top-level fields; empty keys return full records.
func readTaskHeaders(ctx context.Context, client *gramps.Client, keys string) ([]Object, error) {
	rules, err := Encode(TagFilter(TaskTag))
	if err != nil {
		return nil, err
	}
	query := url.Values{"rules": {string(rules)}}
	if keys != "" {
		query.Set("keys", keys)
	}
	result, err := ReadCollection(ctx, client, "sources/", query, 1000)
	if err != nil {
		return nil, err
	}
	return result.Records, nil
}

func TaskSummary(record Object) Object {
	priority := AttributeValue(record, "Priority")
	for _, p := range taskPriorities {
		if p.value == priority {
			priority = p.name
		}
	}
	return Object{
		"handle":    record["handle"],
		"gramps_id": record["gramps_id"],
		"title":     record.Str("title"),
		"status":    AttributeValue(record, "Status"),
		"priority":  priority,
	}
}

func TaskPriorityValue(name string) (string, error) {
	for _, p := range taskPriorities {
		if strings.EqualFold(p.name, name) {
			return p.value, nil
		}
	}
	return "", errors.New("priority must be high, medium or low")
}

// CompareTaskPriority sorts task summaries from highest to lowest priority.
func CompareTaskPriority(a, b Object) int {
	return cmp.Compare(taskPriorityRank(a.Str("priority")), taskPriorityRank(b.Str("priority")))
}

func taskPriorityRank(name string) int {
	i := slices.IndexFunc(taskPriorities, func(p struct{ name, value string }) bool { return p.name == name })
	if i < 0 {
		return len(taskPriorities)
	}
	return i
}

// TaskListOptions selects and pages native task sources.
type TaskListOptions struct {
	Paging             Paging
	Statuses, Subjects []string
	Priority           string
	IncludeDone        bool
	// Records returns complete task sources instead of summaries.
	Records bool
}

// ListTasks reads every task header, keeps those matching the options and
// returns the selected pages, highest priority first. Totals and ordering describe the
// complete matching set. Without status filters, Done tasks need IncludeDone.
// Subject filters match tasks sharing a To Do description note with any subject.
func ListTasks(ctx context.Context, client *gramps.Client, options TaskListOptions) (Collection, error) {
	lookup := NewLookup(client)
	wanted, err := taskSubjectNotes(ctx, lookup, options.Subjects)
	if err != nil {
		return Collection{}, err
	}
	keys := "handle,gramps_id,title,attribute_list"
	if len(options.Subjects) > 0 {
		keys += ",note_list"
	}
	if options.Records {
		keys = ""
	}
	headers, err := readTaskHeaders(ctx, client, keys)
	if err != nil {
		return Collection{}, err
	}
	type match struct{ value, summary Object }
	matches := []match{}
	for _, record := range headers {
		summary := TaskSummary(record)
		statusMatch := len(options.Statuses) == 0
		for _, status := range options.Statuses {
			if strings.EqualFold(summary.Str("status"), status) {
				statusMatch = true
			}
		}
		if !statusMatch {
			continue
		}
		if len(options.Statuses) == 0 && !options.IncludeDone && summary.Str("status") == "Done" {
			continue
		}
		if options.Priority != "" && !strings.EqualFold(summary.Str("priority"), options.Priority) {
			continue
		}
		if len(options.Subjects) > 0 {
			matched, err := SharesToDoNote(ctx, lookup, record, wanted)
			if err != nil {
				return Collection{}, err
			}
			if !matched {
				continue
			}
		}
		value := summary
		if options.Records {
			value = record
		}
		matches = append(matches, match{value, summary})
	}
	slices.SortStableFunc(matches, func(x, y match) int {
		return cmp.Or(CompareTaskPriority(x.summary, y.summary), cmp.Compare(x.summary.Str("gramps_id"), y.summary.Str("gramps_id")), cmp.Compare(x.summary.Str("handle"), y.summary.Str("handle")))
	})
	tasks := make([]Object, len(matches))
	for i, match := range matches {
		tasks[i] = match.value
	}
	total := len(tasks)
	result := Collection{Total: &total, Page: options.Paging.Page, PageSize: options.Paging.PageSize()}
	result.Records, result.Complete, result.NextPage = PageOf(tasks, options.Paging)
	return result, nil
}

// IsTaskDescriptionNote identifies the native type used for task descriptions.
func IsTaskDescriptionNote(note Object) bool { return note.Str("type") == "To Do" }

// SharesToDoNote reports whether a task's To Do description note is also
// linked from one of the wanted subjects.
func SharesToDoNote(ctx context.Context, lookup *Lookup, task Object, wanted map[string]bool) (bool, error) {
	handles, _, err := task.HandlesField("note_list")
	if err != nil {
		return false, fmt.Errorf("task %w", err)
	}
	handles = slices.DeleteFunc(handles, func(handle string) bool { return !wanted[handle] })
	if err := lookup.Batch(ctx, Notes, handles); err != nil {
		return false, err
	}
	for _, handle := range handles {
		note, err := lookup.ByHandle(ctx, Notes, handle)
		if err != nil {
			return false, err
		}
		if IsTaskDescriptionNote(note) {
			return true, nil
		}
	}
	return false, nil
}

// TaskDescriptions returns a task's To Do description notes in list order.
func TaskDescriptions(ctx context.Context, lookup *Lookup, task Object) ([]Object, error) {
	handles, _, err := task.HandlesField("note_list")
	if err != nil {
		return nil, fmt.Errorf("task %w", err)
	}
	notes := Notes
	if err := lookup.Batch(ctx, notes, handles); err != nil {
		return nil, err
	}
	descriptions := []Object{}
	for _, handle := range handles {
		note, err := lookup.ByHandle(ctx, notes, handle)
		if err != nil {
			return nil, err
		}
		if IsTaskDescriptionNote(note) {
			descriptions = append(descriptions, note)
		}
	}
	return descriptions, nil
}

// DescriptionSubjects returns the records other than the task whose own note
// list links a task's description note, in backlink order. The note shared
// elsewhere, such as on a name or event reference, does not make a subject.
func DescriptionSubjects(ctx context.Context, lookup *Lookup, task, note Object) ([]Reference, error) {
	incoming, err := lookup.Incoming(ctx, Notes, note.Str("handle"))
	if err != nil {
		return nil, err
	}
	incoming = slices.DeleteFunc(incoming, func(ref Reference) bool {
		return ref.Type == Sources && ref.Handle == task.Str("handle")
	})
	if err := lookup.BatchReferences(ctx, incoming); err != nil {
		return nil, err
	}
	subjects := []Reference{}
	for _, ref := range incoming {
		record, err := lookup.BorrowByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return nil, err
		}
		if slices.Contains(HandleValues(record, "note_list"), note.Str("handle")) {
			subjects = append(subjects, ref)
		}
	}
	return subjects, nil
}

func taskSubjectNotes(ctx context.Context, lookup *Lookup, subjects []string) (map[string]bool, error) {
	// Establish exact subjects first and collect only their root note handles.
	wanted := map[string]bool{}
	for _, subject := range subjects {
		_, record, err := lookup.Target(ctx, subject)
		if err != nil {
			return nil, err
		}
		notes, _, err := record.HandlesField("note_list")
		if err != nil {
			return nil, fmt.Errorf("subject %w", err)
		}
		for _, handle := range notes {
			wanted[handle] = true
		}
	}
	return wanted, nil
}

// TaskSummaryText displays the task fields returned by TaskSummary.
type TaskSummaryText struct {
	Summary Object `json:",embed"`
}

func (s TaskSummaryText) WriteText(w io.Writer) error {
	p := output.NewText(w)
	s.RenderText(p)
	return p.Err()
}

func (s TaskSummaryText) RenderText(p *output.Layout) {
	task := s.Summary
	p.Line(task.Str("gramps_id"), task.Str("title"))
	p.Fields(output.Field("Status", task.Str("status")), output.Field("Priority", task.Str("priority")))
}

func TaskRows(p *output.Layout, tasks Listing[Object], label, more string) {
	tasks.RenderText(p, label, more, []string{"ID", "Title", "Status", "Priority"}, func(task Object) []string {
		return []string{task.Str("gramps_id"), task.Str("title"), task.Str("status"), task.Str("priority")}
	})
}
