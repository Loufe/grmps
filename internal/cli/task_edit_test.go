package cli

import (
	"context"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestTaskEditRunnerPreservesNativeMetadataAndSkipsNoOps(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	server.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Task","note_list":["n1"],"tag_list":["todo"],"attribute_list":[{"type":"Status","value":"Open","future":9007199254740993},{"type":"Priority","value":"5","private":true},{"type":"Custom","value":"Keep","future":"metadata"}],"future":{"keep":"all"}}`)
	before := server.Record(resource.Sources, "s1")
	runtime := write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	options := write.TaskEdit{Ref: "S1", TaskInput: planmodel.TaskInput{Status: "in progress", Priority: "high"}, DryRun: true}
	result, err := runtime.EditTask(context.Background(), options)
	if err != nil || writetest.Document(t, result.Preview)["dry_run"] != true || len(mutations(server.Requests())) != 0 {
		t.Fatalf("task preview failed or wrote: %v, %v", result, err)
	}
	options.DryRun = false
	result, err = runtime.EditTask(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	stored := server.Record(resource.Sources, "s1")
	attrs := resource.List(stored["attribute_list"])
	if !reflect.DeepEqual(result.Record, stored) || attrs[0].Str("value") != "In Progress" || attrs[0].Str("future") != "9007199254740993" || attrs[1].Str("value") != "1" || attrs[1]["private"] != true || !reflect.DeepEqual(attrs[2], resource.List(before["attribute_list"])[2]) || !reflect.DeepEqual(stored["future"], before["future"]) || !reflect.DeepEqual(stored["note_list"], before["note_list"]) {
		t.Fatalf("task runner lost attributes, description or readback: %v", stored)
	}
	start := len(server.Requests())
	result, err = runtime.EditTask(context.Background(), options)
	if err != nil || len(result.Changes) != 0 || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("unchanged task sent an update: %v, %v", result, err)
	}
	start = len(server.Requests())
	options.Status = "Finished"
	if _, err := runtime.EditTask(context.Background(), options); err == nil || len(server.Requests()) != start {
		t.Fatal("invalid task input contacted the server")
	}
}

func TestTaskEditRejectsMalformedAndAmbiguousAttributes(t *testing.T) {
	t.Parallel()
	for _, attrs := range []string{`{"unknown":"shape"}`, `["unknown"]`, `[{"type":"Status","value":"Open"},{"type":"Status","value":"Blocked"}]`} {
		t.Run(attrs, func(t *testing.T) {
			server, base := recordServer(t)
			server.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
			server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","tag_list":["todo"],"attribute_list":`+attrs+`}`)
			if _, _, err := execute(t, "", append(base, "tasks", "edit", "S1", "--status", "Done")...); err == nil || len(mutations(server.Requests())) != 0 {
				t.Fatalf("malformed/ambiguous attributes were overwritten: %v", err)
			}
		})
	}
}

func TestTypedUpdateRawOutputUsesStoredRecord(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","tag_list":["todo"],"attribute_list":[],"future":9007199254740993}`)
	server.SeedJSON(t, "people", editablePerson)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth"}`)
	for _, args := range [][]string{{"tasks", "edit", "S1", "--status", "Done", "--result", "record"}, {"people", "edit", "p1", "--given", "Alex Jordan", "--result", "record"}} {
		out, _, err := execute(t, "", append(base, args...)...)
		if err != nil || !strings.Contains(out, "9007199254740993") || strings.Contains(out, `"verified":true`) {
			t.Fatalf("typed raw output was still a summary: %s, %v", out, err)
		}
	}
}

func TestTaskEditDescriptionAndSubjects(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Question","tag_list":["todo"],"note_list":["n1"],"attribute_list":[],"future":9007199254740993}`)
	server.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"To Do","text":{"string":"Old description","tags":[],"future":"keep"},"tag_list":["todo"],"private":true}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","note_list":["other","n1"],"future":"keep"}`)
	server.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","note_list":[],"future":9007199254740993}`)
	args := append(slices.Clone(base), "tasks", "edit", "S1", "--title", "Revised question", "--text", "New description", "--subject", "person:I2")
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil || len(mutations(server.Requests())) != 0 || !strings.Contains(out, "note_list") {
		t.Fatalf("preview: %s %v", out, err)
	}
	out, _, err = execute(t, "", append(args, "--result", "record")...)
	if err != nil || !strings.Contains(out, "9007199254740993") || !strings.Contains(out, "Revised question") {
		t.Fatalf("edit: %s %v", out, err)
	}
	if got := server.Record(resource.Notes, "n1"); got.Obj("text").Str("string") != "New description" || got.Obj("text").Str("future") != "keep" || got["private"] != true {
		t.Fatal(got)
	}
	if got := server.Record(resource.People, "p1"); !reflect.DeepEqual(got["note_list"], []any{"other"}) || got.Str("future") != "keep" {
		t.Fatal(got)
	}
	if got := server.Record(resource.People, "p2"); !reflect.DeepEqual(got["note_list"], []any{"n1"}) || got.Str("future") != "9007199254740993" {
		t.Fatal(got)
	}
	start := len(server.Requests())
	if _, _, err = execute(t, "", args...); err != nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("repeated edit wrote: %v", err)
	}
	if _, _, err = execute(t, "", append(base, "tasks", "edit", "S1", "--clear-subjects")...); err != nil {
		t.Fatal(err)
	}
	if len(server.Record(resource.People, "p2")["note_list"].([]any)) != 0 {
		t.Fatal("subject not cleared")
	}
}

func TestTaskEditDescriptionCreatesAndDisambiguates(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Question","tag_list":["todo"],"note_list":[],"attribute_list":[]}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","note_list":[]}`)
	if _, _, err := execute(t, "", append(base, "tasks", "edit", "S1", "--text", "New description", "--subject", "person:missing")...); err == nil || len(mutations(server.Requests())) != 0 {
		t.Fatal("invalid subject wrote")
	}
	if _, _, err := execute(t, "", append(base, "tasks", "edit", "S1", "--text", "New description", "--subject", "person:I1")...); err != nil {
		t.Fatal(err)
	}
	notes := server.Records(resource.Notes)
	if len(notes) != 1 || notes[0].Str("type") != "To Do" || !reflect.DeepEqual(server.Record(resource.People, "p1")["note_list"], []any{notes[0].Str("handle")}) {
		t.Fatal(notes)
	}
	server.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"To Do","text":{"string":"Other","tags":[]}}`)
	task := server.Record(resource.Sources, "s1")
	task["note_list"] = append(task["note_list"].([]any), "n2")
	server.Seed(t, "sources", task)
	start := len(server.Requests())
	if _, _, err := execute(t, "", append(base, "tasks", "edit", "S1", "--text", "Revised")...); err == nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatal("ambiguous note edited")
	}
	out, _, err := execute(t, "", append(base, "tasks", "edit", "S1", "--text", "Revised", "--description-note", "N2", "--result", "record")...)
	if err != nil || !strings.Contains(out, `"title":"Question"`) || server.Record(resource.Notes, "n2").Obj("text").Str("string") != "Revised" {
		t.Fatalf("selected note: %s %v", out, err)
	}
}
