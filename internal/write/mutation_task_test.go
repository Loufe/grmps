package write

import (
	"context"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestTaskCreationPlansFixedHandlesAndReusesTag(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","note_list":[],"future":9007199254740993}`)
	ctx := context.Background()
	lookup := resource.NewPlanningLookup(fake.Client())
	title, text := "Find baptism", "Inspect register"
	subjects := []string{"person:I1"}
	input := planmodel.TaskInput{Title: &title, Text: &text, Subjects: &subjects}
	plan, err := PlanTask(ctx, lookup, "", input)
	if err != nil || len(plan.Steps) != 4 || plan.RecordStep != 2 {
		t.Fatal(plan, err)
	}
	tag, note, task, subject := plan.Steps[0], plan.Steps[1], plan.Steps[2], plan.Steps[3]
	if tag.Type != resource.Tags || note.Type != resource.Notes || task.Type != resource.Sources || subject.Type != resource.People || !reflect.DeepEqual(task.After["tag_list"], []any{tag.After.Str("handle")}) || !reflect.DeepEqual(task.After["note_list"], []any{note.After.Str("handle")}) || !reflect.DeepEqual(subject.After["note_list"], task.After["note_list"]) || subject.After.Str("future") != "9007199254740993" || resource.AttributeValue(task.After, "Status") != "Open" || resource.AttributeValue(task.After, "Priority") != "5" {
		t.Fatal(plan)
	}
	second, err := PlanTask(ctx, lookup, "", planmodel.TaskInput{Title: &title, Text: &text})
	if err != nil || len(second.Steps) != 2 || !reflect.DeepEqual(second.Steps[1].After["tag_list"], task.After["tag_list"]) {
		t.Fatal("planned tag was duplicated", second, err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("planning wrote", request)
		}
	}
	execution, err := testSession(t, fake.Writer()).Execute(ctx, plan.Steps)
	if err != nil || !execution.Outcome.Verified || len(execution.Records) != 4 {
		t.Fatal(execution, err)
	}
	noop, err := PlanTask(ctx, resource.NewLookup(fake.Client()), execution.Records[plan.RecordStep].Str("gramps_id"), planmodel.TaskInput{Status: "Open"})
	if err != nil || len(noop.Steps) != 0 || noop.RecordStep != -1 {
		t.Fatal("unchanged task has writes", noop, err)
	}
}

func TestTaskEditCreatesDescriptionBeforeItsReferences(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	fake.SeedJSON(t, "sources", `{"handle":"s","gramps_id":"S1","tag_list":["todo"],"note_list":[],"attribute_list":[],"future":9007199254740993}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","note_list":[]}`)
	text := "New description"
	subjects := []string{"person:I1"}
	plan, err := PlanTask(context.Background(), resource.NewLookup(fake.Client()), "S1", planmodel.TaskInput{Text: &text, Subjects: &subjects})
	if err != nil || len(plan.Steps) != 3 || plan.RecordStep != 1 || plan.Steps[0].Before != nil || plan.Steps[0].Type != resource.Notes {
		t.Fatal(plan, err)
	}
	handle := plan.Steps[0].After.Str("handle")
	if !reflect.DeepEqual(plan.Steps[1].After["note_list"], []any{handle}) || !reflect.DeepEqual(plan.Steps[2].After["note_list"], []any{handle}) || plan.Steps[1].After.Str("future") != "9007199254740993" || len(plan.Steps[1].Before["note_list"].([]any)) != 0 {
		t.Fatal(plan)
	}
	start := len(fake.Requests())
	if _, err := PlanTask(context.Background(), resource.NewLookup(fake.Client()), "S1", planmodel.TaskInput{Status: "invalid"}); err == nil || len(fake.Requests()) != start {
		t.Fatal("invalid task edit contacted server")
	}
}
