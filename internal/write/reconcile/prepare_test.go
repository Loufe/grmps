package reconcile

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestPrepareReconciliationOrdersCombinedWritesWithoutCLI(t *testing.T) {
	fake := grampsfake.New(t)
	operations := []planmodel.Operation{
		{Type: "citation", Key: "entry", Input: resource.Object{"source_handle": "$register", "page": "Entry 42"}},
		{Type: "source", Key: "register", Input: resource.Object{"title": "$literal_title"}},
		{Type: "source", Ref: "$register", Input: resource.Object{"author": "Parish clerk"}},
		{Type: "source", Ref: "$register", Input: resource.Object{"note_list": []any{"$transcript"}}},
		{Type: "note", Key: "transcript", Input: resource.Object{"type": "Transcript", "text": map[string]any{"string": "Exact transcription"}}},
	}
	plan, err := Prepare(context.Background(), fake.Client(), operations)
	if err != nil || len(plan.Steps) != 3 || plan.Server == "" || plan.Tree != "fake-tree" {
		t.Fatal(plan, err)
	}
	note, source, citation := plan.Steps[0], plan.Steps[1], plan.Steps[2]
	if note.Type != resource.Notes || source.Type != resource.Sources || citation.Type != resource.Citations || source.After.Str("title") != "$literal_title" || source.After.Str("author") != "Parish clerk" || !reflect.DeepEqual(source.After["note_list"], []any{note.After.Str("handle")}) || citation.After.Str("source_handle") != source.After.Str("handle") || plan.Results["register"].Handle != source.After.Str("handle") {
		t.Fatal("combined writes lost references or order", plan)
	}
	if operations[0].Input.Str("source_handle") != "$register" || !reflect.DeepEqual(operations[3].Input["note_list"], []any{"$transcript"}) {
		t.Fatal("preparation changed caller input", operations)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("preparation wrote", request)
		}
	}
}

func TestPrepareReconciliationKeepsCollidingIDAndHandleOwnersSeparate(t *testing.T) {
	for _, refs := range [][]string{{"id:shared", "handle:shared"}, {"handle:shared", "id:shared"}} {
		fake := grampsfake.New(t)
		fake.SeedJSON(t, "sources", `{"handle":"shared","gramps_id":"S1","title":"Handle owner","author":""}`)
		fake.SeedJSON(t, "sources", `{"handle":"other","gramps_id":"shared","title":"ID owner","author":""}`)
		operations := []planmodel.Operation{
			{Type: "source", Key: "first", Ref: refs[0], Input: resource.Object{"author": "First edit"}},
			{Type: "source", Ref: refs[1], Input: resource.Object{"author": "Second edit"}},
			{Type: "source", Ref: "$first", Input: resource.Object{"pubinfo": "First owner overlay"}},
		}
		plan, err := Prepare(t.Context(), fake.Client(), operations)
		if err != nil || len(plan.Steps) != 2 {
			t.Fatal("identifier collision merged distinct planned records", plan, err)
		}
		for _, step := range plan.Steps {
			first := step.After.Str("handle") == plan.Results["first"].Handle
			want := "Second edit"
			if first {
				want = "First edit"
			}
			if step.After.Str("author") != want || step.Before.Str("author") != "" || first && step.After.Str("pubinfo") != "First owner overlay" {
				t.Fatal("planned overlay edited the wrong owner", step)
			}
		}
		for _, request := range fake.Requests() {
			if request.Method != "GET" {
				t.Fatal("preparation wrote records", request)
			}
		}
	}
}

func TestPrepareReconciliationRetainsOriginalsAndNoOpGuards(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "sources", `{"handle":"s","gramps_id":"S1","title":"Register","author":"","pubinfo":"","abbrev":"","future":9007199254740993}`)
	fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1","source_handle":"s"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","citation_list":["c"],"future":"keep"}`)
	operations := []planmodel.Operation{
		{Type: "citation", Ref: "C1", To: []string{"person:I1"}},
		{Type: "source", Key: "register", Ref: "S1", Input: resource.Object{"author": "Clerk"}},
		{Type: "source", Ref: "s", Input: resource.Object{"abbrev": "PR"}},
		{Type: "source", Key: "same_record", Ref: "$register", Input: resource.Object{"pubinfo": "Archive"}},
		{Type: "source", Ref: "S1", Input: resource.Object{"author": "Clerk"}},
	}
	ctx := context.Background()
	plan, err := Prepare(ctx, fake.Client(), operations)
	if err != nil || len(plan.Steps) != 1 || len(plan.Guards) != 2 || plan.Results["register"] != plan.Results["same_record"] {
		t.Fatal(plan, err)
	}
	step := plan.Steps[0]
	if step.Before.Str("author") != "" || step.Before.Str("pubinfo") != "" || step.After.Str("author") != "Clerk" || step.After.Str("pubinfo") != "Archive" || step.After.Str("abbrev") != "PR" || step.After.Str("future") != "9007199254740993" {
		t.Fatal("combined patches lost original snapshot", step)
	}
	ready, conflicts, err := Check(ctx, fake.Client(), plan)
	if err != nil || len(conflicts) != 0 || !ready.Ready {
		t.Fatal(ready, err)
	}
	person := fake.Record(resource.People, "p")
	person["future"] = "intervening edit"
	fake.Seed(t, "people", person)
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	checked, conflicts, err := Check(ctx, fake.Client(), plan)
	if err != nil || len(conflicts) != 1 || checked.Ready || !strings.Contains(conflicts[0].Error(), "guarded person") {
		t.Fatal("no-op subject lost its guard", checked, conflicts, err)
	}
	if _, _, err := loadAndApply(ctx, fake.Writer(), path, ApplyOptions{BatchSize: 1}); err == nil {
		t.Fatal("guard conflict applied a write")
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("guard conflict wrote", request)
		}
	}
}

func TestPrepareReconciliationRejectsDependencyErrorsBeforeRequests(t *testing.T) {
	fake := grampsfake.New(t)
	cases := [][]planmodel.Operation{
		nil,
		{{Type: "citation", Input: resource.Object{"source_handle": "$missing"}}},
		{{Type: "source", Key: "wrong", Input: resource.Object{"title": "Register", "note_list": []any{"$wrong"}}}},
		{{Type: "source", Key: "same", Input: resource.Object{"title": "One"}}, {Type: "source", Key: "same", Input: resource.Object{"title": "Two"}}},
		{{Type: "source", Key: "invalid/key", Input: resource.Object{"title": "One"}}},
		{{Type: "place", Key: "one", Input: resource.Object{"placeref_list": []any{map[string]any{"ref": "$two"}}}}, {Type: "place", Key: "two", Input: resource.Object{"placeref_list": []any{map[string]any{"ref": "$one"}}}}},
		{{Type: "source", RepositoryRefs: []resource.Object{{"ref": "$missing"}}}},
		{{Type: "source", Key: "source", RepositoryRefs: []resource.Object{{"ref": "$source"}}}},
		{{Type: "person", RepositoryRefs: []resource.Object{{"ref": "R1"}}}},
		{{Type: "source", RepositoryRefs: []resource.Object{{"call_number": "Missing reference"}}}},
		{{Type: "source", RepositoryRefs: []resource.Object{{"ref": "R1", "future": "unknown input"}}}},
	}
	for _, operations := range cases {
		if _, err := Prepare(context.Background(), fake.Client(), operations); err == nil || len(fake.Requests()) != 0 {
			t.Fatal("invalid dependencies contacted server", operations, err)
		}
	}
}

func TestPrepareReconciliationRejectsIncompatibleCombinedWrites(t *testing.T) {
	fake := grampsfake.New(t)
	for _, tc := range []struct {
		operations []planmodel.Operation
		message    string
	}{
		{[]planmodel.Operation{{Type: "source", Key: "register", Input: resource.Object{"title": "Register"}}, {Type: "source", Ref: "$register", Input: resource.Object{"title": "Replacement"}}}, "incompatible"},
		{[]planmodel.Operation{{Type: "place", Key: "one", Input: resource.Object{"name": map[string]any{"value": "One"}}}, {Type: "place", Key: "two", Input: resource.Object{"placeref_list": []any{map[string]any{"ref": "$one"}}}}, {Type: "place", Ref: "$one", Input: resource.Object{"placeref_list": []any{map[string]any{"ref": "$two"}}}}}, "cycle"},
	} {
		if _, err := Prepare(context.Background(), fake.Client(), tc.operations); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Fatal("unsafe combination accepted", tc.operations, err)
		}
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("invalid combination wrote", request)
		}
	}
}

func TestSavedRepositoryReferencesOrderDependenciesAndRejectUnsafeLists(t *testing.T) {
	fake := grampsfake.New(t)
	plan, err := Prepare(context.Background(), fake.Client(), []planmodel.Operation{
		{Type: "source", Key: "source", Input: resource.Object{"title": "Register"}, RepositoryRefs: []resource.Object{{"ref": "$archive", "call_number": "Book 1", "media_type": "Book"}}},
		{Type: "repository", Key: "archive", Input: resource.Object{"name": "Archive", "type": "Archive"}},
	})
	if err != nil || len(plan.Steps) != 2 || plan.Steps[0].Type != resource.Repositories || plan.Steps[1].Type != resource.Sources || resource.List(plan.Steps[1].After["reporef_list"])[0].Str("ref") != plan.Results["archive"].Handle {
		t.Fatal("repository forward reference lost dependency ordering", plan, err)
	}
	fake.SeedJSON(t, "repositories", `{"handle":"archive","gramps_id":"R1","name":"Archive","type":"Archive"}`)
	for _, stored := range []string{
		`null`,
		`"broken"`,
		`[null]`,
		`[{"call_number":"Missing target"}]`,
		`[{"ref":"archive","call_number":"Book 1","media_type":"Book"},{"ref":"archive","call_number":"Book 1","media_type":"Book"}]`,
	} {
		fake.SeedJSON(t, "sources", `{"handle":"register","gramps_id":"S1","title":"Register","reporef_list":`+stored+`}`)
		_, err := Prepare(context.Background(), fake.Client(), []planmodel.Operation{
			{Type: "source", Ref: "register", RepositoryRefs: []resource.Object{{"ref": "archive", "call_number": "Book 1", "media_type": "Book"}}},
		})
		if err == nil || !strings.Contains(err.Error(), "reporef_list") {
			t.Fatal("unsafe stored repository links were replaced or accepted", stored, err)
		}
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("repository preparation wrote records", request)
		}
	}
}

func TestPrepareReconciliationReusesAPlannedTaskTag(t *testing.T) {
	fake := grampsfake.New(t)
	title, text := "Search the register", "Check the 1851 register."
	plan, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{
		{Type: "tag", Key: "todo", Input: resource.Object{"name": resource.TaskTag}},
		{Type: "source", Task: &planmodel.TaskInput{Title: &title, Text: &text}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tags := []string{}
	for _, step := range plan.Steps {
		if step.Type == resource.Tags {
			tags = append(tags, step.After.Str("handle"))
		}
	}
	task := plan.Steps[len(plan.Steps)-1]
	if len(tags) != 1 || task.Type != resource.Sources || !reflect.DeepEqual(task.After["tag_list"], []any{tags[0]}) {
		t.Fatal("task did not reuse the planned ToDo tag", plan.Steps)
	}
}

func TestPrepareReconciliationMovesAnIdentityBetweenPeople(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "people", `{"handle":"a","gramps_id":"I1","primary_name":{"first_name":"Ada"},"attribute_list":[{"type":"FamilySearch ID","value":"TEST-123"}],"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1}`)
	fake.SeedJSON(t, "people", `{"handle":"b","gramps_id":"I2","primary_name":{"first_name":"Ada"},"attribute_list":[],"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1}`)
	plan, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{
		{Type: "person", Ref: "I1", Input: resource.Object{"attribute_list": []any{}}},
		{Type: "person", Ref: "I2", Input: resource.Object{"attribute_list": []any{map[string]any{"type": "FamilySearch ID", "value": "TEST-123"}}}},
	})
	if err != nil || len(plan.Steps) != 2 {
		t.Fatal("identity move was refused", plan.Steps, err)
	}
	if _, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{
		{Type: "person", Ref: "I2", Input: resource.Object{"attribute_list": []any{map[string]any{"type": "FamilySearch ID", "value": "TEST-123"}}}},
	}); err == nil || !strings.Contains(err.Error(), "already belongs to person a") {
		t.Fatal("identity still owned by another person was accepted", err)
	}
}
