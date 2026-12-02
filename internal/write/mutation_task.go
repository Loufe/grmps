package write

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// TaskCreate creates an open task whose description note is attached to the
// records it concerns.
type TaskCreate struct {
	planmodel.TaskInput

	DryRun bool
}

// CreateTask creates the task and its description links, or previews them
// with DryRun.
func (runtime Runtime) CreateTask(ctx context.Context, options TaskCreate) (MutationResult, error) {
	if err := options.Validate(); err != nil {
		return MutationResult{}, err
	}
	plan, err := PlanTask(ctx, resource.NewLookup(runtime.Client()), "", options.TaskInput)
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, options.DryRun)
}

// TaskEdit changes only the supplied fields of the task Ref.
type TaskEdit struct {
	planmodel.TaskInput

	Ref    string
	DryRun bool
}

// Validate checks the edit without contacting the server.
func (o TaskEdit) Validate() error {
	if o.Ref == "" {
		return fault.InvalidInput(errors.New("task reference is required"))
	}
	return fault.InvalidInput(o.TaskInput.Validate())
}

// EditTask applies the edit to the stored task, or previews it with DryRun.
func (runtime Runtime) EditTask(ctx context.Context, options TaskEdit) (MutationResult, error) {
	if err := options.Validate(); err != nil {
		return MutationResult{}, err
	}
	plan, err := PlanTask(ctx, resource.NewLookup(runtime.Client()), options.Ref, options.TaskInput)
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, options.DryRun)
}

// PlanTask prepares a native task and its description attachments. An empty ref
// creates a task; existing tasks retain their unrelated notes and attributes.
func PlanTask(ctx context.Context, lookup *resource.Lookup, ref string, input planmodel.TaskInput) (MutationPlan, error) {
	if ref != "" {
		return planTaskEdit(ctx, lookup, ref, input)
	}
	if input.Title == nil || input.Text == nil || strings.TrimSpace(*input.Title) == "" || strings.TrimSpace(*input.Text) == "" {
		return MutationPlan{}, fmt.Errorf("task creation requires nonempty title and text")
	}
	if input.Status == "" {
		input.Status = "Open"
	}
	if input.Priority == "" {
		input.Priority = "medium"
	}
	changes, err := input.Attributes()
	if err != nil {
		return MutationPlan{}, err
	}
	tag, steps, err := taskTag(ctx, lookup)
	if err != nil {
		return MutationPlan{}, err
	}
	note, err := Create(resource.Notes, resource.NewNote("To Do", *input.Text, []string{tag.Str("handle")}))
	if err != nil {
		return MutationPlan{}, err
	}
	steps = append(steps, note)
	attrs := []any{}
	for _, item := range changes {
		attrs = append(attrs, map[string]any(item))
	}
	task, err := Create(resource.Sources, resource.Object{"_class": "Source", "title": strings.TrimSpace(*input.Title), "tag_list": []any{tag.Str("handle")}, "note_list": []any{note.After.Str("handle")}, "attribute_list": attrs})
	if err != nil {
		return MutationPlan{}, err
	}
	index := len(steps)
	steps = append(steps, task)
	var subjects []string
	if input.Subjects != nil {
		subjects = *input.Subjects
	}
	targets, err := ResolveSubjects(ctx, lookup, subjects)
	if err != nil {
		return MutationPlan{}, err
	}
	links, err := NoteLinkSteps(note.After.Str("handle"), targets)
	if err != nil {
		return MutationPlan{}, err
	}
	steps = append(steps, links...)
	return MutationPlan{Steps: steps, RecordStep: index, Result: MutationResult{Kind: task.Type, Record: task.After, Linked: targets}}, nil
}

func planTaskEdit(ctx context.Context, lookup *resource.Lookup, ref string, input planmodel.TaskInput) (MutationPlan, error) {
	changes, err := input.Attributes()
	if err != nil {
		return MutationPlan{}, err
	}
	mutation := MutationInput{Kind: resource.Sources, Ref: ref}
	var extra []Step
	plan, err := PlanPrepared(ctx, lookup, mutation, func(ctx context.Context, lookup *resource.Lookup, task resource.Object) (resource.Object, error) {
		if _, err := resource.FindTask(ctx, lookup, ref); err != nil {
			return nil, err
		}
		for _, change := range changes {
			if err := resource.SetAttribute(task, change); err != nil {
				return nil, err
			}
		}
		if input.Title != nil {
			task["title"] = strings.TrimSpace(*input.Title)
		}
		if input.Text != nil || input.Subjects != nil {
			var err error
			extra, err = taskDescriptionSteps(ctx, lookup, task, input)
			if err != nil {
				return nil, err
			}
		}
		return task, nil
	})
	if err != nil {
		return MutationPlan{}, err
	}
	// Created tag and description records precede the task that references them.
	created := 0
	for created < len(extra) && extra[created].Before == nil {
		created++
	}
	plan.Steps = slices.Concat(extra[:created], plan.Steps, extra[created:])
	if plan.RecordStep >= 0 {
		plan.RecordStep += created
	}
	return plan, nil
}

// taskTag finds the native ToDo tag, planning its creation when it is absent.
func taskTag(ctx context.Context, lookup *resource.Lookup) (resource.Object, []Step, error) {
	tag, err := lookup.TagByName(ctx, resource.TaskTag)
	if err != nil || tag != nil {
		return tag, []Step{}, err
	}
	step, err := Create(resource.Tags, resource.Object{"_class": "Tag", "name": resource.TaskTag})
	if err != nil {
		return nil, nil, err
	}
	if err := lookup.Remember(step.Type, step.After); err != nil {
		return nil, nil, err
	}
	return step.After, []Step{step}, nil
}

func taskDescriptionSteps(ctx context.Context, lookup *resource.Lookup, task resource.Object, input planmodel.TaskInput) ([]Step, error) {
	selected, err := selectTaskDescription(ctx, lookup, task, input.DescriptionNote)
	if err != nil {
		return nil, err
	}
	created := selected == nil
	steps, selected, err := writeTaskDescription(ctx, lookup, task, selected, input.Text)
	if err != nil {
		return nil, err
	}
	if input.Subjects == nil {
		return steps, nil
	}
	subjects, wanted, err := taskSubjects(ctx, lookup, task, selected, *input.Subjects, created)
	if err != nil {
		return nil, err
	}
	for _, subject := range subjects {
		key := subject.Kind.Name + "/" + subject.Record.Str("handle")
		var add, remove []string
		if wanted[key] {
			add = []string{selected.Str("handle")}
		} else {
			remove = []string{selected.Str("handle")}
		}
		step, err := editStep(subject.Kind, subject.Ref, subject.Record, func(after resource.Object) error {
			return resource.EditHandleList(after, "note_list", add, remove)
		})
		if err != nil {
			return nil, err
		}
		if step.changed() {
			steps = append(steps, step)
		}
	}
	return steps, nil
}

// selectTaskDescription returns the task's single To Do note, or the one the
// caller selected, or nil when the task has none.
func selectTaskDescription(ctx context.Context, lookup *resource.Lookup, task resource.Object, choice string) (resource.Object, error) {
	descriptions, err := resource.TaskDescriptions(ctx, lookup, task)
	if err != nil {
		return nil, err
	}
	var selected resource.Object
	for _, note := range descriptions {
		if choice != "" && note.Str("handle") != choice && note.Str("gramps_id") != choice {
			continue
		}
		if selected != nil {
			return nil, fmt.Errorf("task has several To Do notes; select --description-note")
		}
		selected = note
	}
	if selected == nil && choice != "" {
		return nil, fmt.Errorf("description note %s is not a To Do note on this task", choice)
	}
	return selected, nil
}

// writeTaskDescription plans the description text: a new tagged To Do note
// linked to the task when it has none, or an edit of the selected note.
func writeTaskDescription(ctx context.Context, lookup *resource.Lookup, task, selected resource.Object, text *string) ([]Step, resource.Object, error) {
	notes := resource.Notes
	steps := []Step{}
	if selected != nil {
		if text == nil {
			return steps, selected, nil
		}
		after, err := resource.ApplyPatch(notes, selected, resource.Object{"text": map[string]any{"string": *text}})
		if err != nil {
			return nil, nil, err
		}
		if len(resource.Changes(selected, after)) > 0 {
			steps = append(steps, Step{Type: notes, Before: selected, After: after, Ref: "note:" + selected.Str("handle")})
		}
		return steps, selected, nil
	}
	if text == nil {
		return nil, nil, fmt.Errorf("task has no To Do description; supply --text")
	}
	tag, tagSteps, err := taskTag(ctx, lookup)
	if err != nil {
		return nil, nil, err
	}
	steps = append(steps, tagSteps...)
	step, err := Create(notes, resource.NewNote("To Do", *text, []string{tag.Str("handle")}))
	if err != nil {
		return nil, nil, err
	}
	steps = append(steps, step)
	if err := resource.EditHandleList(task, "note_list", []string{step.After.Str("handle")}, nil); err != nil {
		return nil, nil, err
	}
	return steps, step.After, nil
}

// taskSubjects returns the requested subjects and, for an existing
// description, the other records that link it, with the requested keys.
func taskSubjects(ctx context.Context, lookup *resource.Lookup, task, selected resource.Object, refs []string, created bool) ([]Subject, map[string]bool, error) {
	targets, err := ResolveSubjects(ctx, lookup, refs)
	if err != nil {
		return nil, nil, err
	}
	wanted := map[string]bool{}
	subjects := []Subject{}
	for _, subject := range targets {
		if subject.Kind == resource.Sources && subject.Record.Str("handle") == task.Str("handle") {
			return nil, nil, fmt.Errorf("a task cannot be its own subject")
		}
		wanted[subject.Kind.Name+"/"+subject.Record.Str("handle")] = true
		subjects = append(subjects, subject)
	}
	if created {
		return subjects, wanted, nil
	}
	linked, err := resource.DescriptionSubjects(ctx, lookup, task, selected)
	if err != nil {
		return nil, nil, err
	}
	seen := maps.Clone(wanted)
	for _, ref := range linked {
		key := ref.Type.Name + "/" + ref.Handle
		if seen[key] {
			continue
		}
		record, err := lookup.ByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return nil, nil, err
		}
		subjects = append(subjects, Subject{Ref: ref.Type.Singular + ":" + ref.Handle, Kind: ref.Type, Record: record})
		seen[key] = true
	}
	return subjects, wanted, nil
}
