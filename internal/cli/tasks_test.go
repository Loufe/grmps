package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestTasks(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	srv.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	srv.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I0001","note_list":[]}`)
	srv.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S0001","title":"Find baptism","tag_list":["todo"],"attribute_list":[{"type":"Status","value":"Open"},{"type":"Priority","value":"5"}]}`)
	srv.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S0002","title":"Urgent","tag_list":["todo"],"attribute_list":[{"type":"Status","value":"Blocked"},{"type":"Priority","value":"1"}]}`)
	srv.SeedJSON(t, "sources", `{"handle":"s3","gramps_id":"S0003","title":"Old","tag_list":["todo"],"attribute_list":[{"type":"Status","value":"Done"}]}`)
	srv.SeedJSON(t, "sources", `{"handle":"s9","gramps_id":"S0009","title":"Ordinary source","tag_list":[]}`)
	out, _, err := execute(t, "", append(base, "tasks", "create", "Find baptism", "--subject", "person:I0001", "--priority", "high", "--text", "  Check Sampletown registers\n")...)
	if err != nil {
		t.Fatal(err)
	}
	var summary resource.Object
	if err := jsoninput.Decode([]byte(out), &summary); err != nil {
		t.Fatal(err)
	}
	note, source := srv.Records(resource.Notes)[0], srv.Record(resource.Sources, summary.Obj("result").Str("handle"))
	updated := srv.Record(resource.People, "p1")
	if note["type"] != "To Do" || fmt.Sprint(note["tag_list"]) != "[todo]" {
		t.Fatalf("incorrect task note: %v", note)
	}
	if note.Obj("text").Str("string") != "  Check Sampletown registers\n" {
		t.Fatalf("task description whitespace changed: %v", note)
	}
	if fmt.Sprint(source["tag_list"]) != "[todo]" || fmt.Sprint(source["note_list"]) != "["+note.Str("handle")+"]" || !strings.Contains(fmt.Sprint(source["attribute_list"]), "value:1") {
		t.Fatalf("incorrect task source: %v", source)
	}
	if fmt.Sprint(updated["note_list"]) != "["+note.Str("handle")+"]" || !strings.Contains(out, `"subjects":["person:I0001"]`) || !strings.Contains(out, `"priority":"high"`) {
		t.Fatalf("description not linked: %v %s", updated, out)
	}

	out, _, err = execute(t, "", append(base, "tasks", "list")...)
	if err != nil || strings.Contains(out, "S0009") || strings.Contains(out, "S0003") || strings.Index(out, "S0002") > strings.Index(out, "S0001") {
		t.Fatalf("incorrect open task list: %v %s", err, out)
	}
	out, _, err = execute(t, "", append(base, "tasks", "list", "--all", "--include-done")...)
	if err != nil || !strings.Contains(out, "S0003") {
		t.Fatalf("--include-done omitted finished tasks: %v %s", err, out)
	}

	out, _, err = execute(t, "", append(base, "tasks", "edit", "S0001", "--status", "in progress")...)
	updated = srv.Record(resource.Sources, "s1")
	if err != nil || !strings.Contains(out, `"status":"In Progress"`) || !strings.Contains(fmt.Sprint(updated["attribute_list"]), "value:In Progress") {
		t.Fatalf("status not updated: %v %s %v", err, out, updated)
	}
	if _, _, err := execute(t, "", append(base, "tasks", "edit", "S0009", "--status", "Done")...); err == nil || !strings.Contains(err.Error(), "not a task") {
		t.Fatalf("updated a source that is not a task: %v", err)
	}
	if _, _, err := execute(t, "", append(base, "tasks", "edit", "S0001", "--status", "Finished")...); ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), "must be Open, In Progress, Blocked or Done") {
		t.Fatalf("accepted an unknown status: %v", err)
	}
}

func TestTaskEditOutputsAddedAttributes(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	srv.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	srv.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Task","tag_list":["todo"],"attribute_list":[]}`)
	// Gramps can normalize unrelated fields; output must use the readback.
	srv.Override("PUT /api/sources/s1", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		var record resource.Object
		body, _ := io.ReadAll(r.Body)
		if err := jsoninput.Decode(body, &record); err != nil {
			t.Error(err)
		}
		record["title"] = "Stored task"
		body, _ = resource.Encode(record)
		r.Body = io.NopCloser(bytes.NewReader(body))
		next(w, r)
	})
	out, _, err := execute(t, "", append(base, "tasks", "edit", "S1", "--status", "Done", "--priority", "high")...)
	if err != nil {
		t.Fatal(err)
	}
	var summary resource.Object
	if err := jsoninput.Decode([]byte(out), &summary); err != nil {
		t.Fatal(err)
	}
	if task := summary.Obj("result"); task.Str("status") != "Done" || task.Str("priority") != "high" || task.Str("title") != "Stored task" {
		t.Fatalf("summary does not match the stored task: %s", out)
	}
}

func TestTaskDeleteRemovesOnlyTasks(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	srv.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	srv.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S0001","title":"Find baptism","tag_list":["todo"]}`)
	srv.SeedJSON(t, "sources", `{"handle":"s9","gramps_id":"S0009","title":"Ordinary source","tag_list":[]}`)
	if _, _, err := execute(t, "", append(base, "tasks", "delete", "S0009", "--dry-run")...); err == nil || !strings.Contains(err.Error(), "not a task") {
		t.Fatalf("ordinary source accepted as a task: %v", err)
	}
	executeConfirmedImport(t, base, "tasks", "delete", "S0001")
	if len(srv.Records(resource.Sources)) != 1 || srv.Records(resource.Sources)[0].Str("handle") != "s9" {
		t.Fatalf("task not deleted alone: %v", srv.Records(resource.Sources))
	}
}
