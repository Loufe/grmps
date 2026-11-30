package cli

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestJQFiltersFullRecordsAndMutationResults(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register","future":9007199254740993}`)
	out, _, err := execute(t, "", append(base, "sources", "get", "S1", "--result", "record", "--jq", ".future + 1")...)
	if err != nil || out != "9007199254740994\n" {
		t.Fatalf("filter lost integer precision: %s, %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "sources", "edit", "S1", "--set", "title=New title", "--jq", ".result.changed[]")...)
	if err != nil || out != "\"title\"\n" {
		t.Fatalf("mutation result filter failed: %s, %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "sources", "get", "S1", "--result", "record", "--pretty", "--jq", "{title, future}")...)
	if err != nil || !strings.Contains(out, "\n  \"future\": 9007199254740993") || !strings.Contains(out, `"title": "New title"`) {
		t.Fatalf("raw/pretty/filter composition failed: %s, %v", out, err)
	}
	start := len(server.Requests())
	for _, query := range []string{"", ".[", "unknown_function"} {
		if _, _, err := execute(t, "", append(base, "sources", "create", "--set", "title=Never created", "--jq", query)...); err == nil {
			t.Fatalf("invalid filter accepted: %s", query)
		}
	}
	if len(server.Requests()) != start {
		t.Fatal("invalid filter contacted the server before validation")
	}
}

func TestNotesAndTasksRawReturnFullStoredRecords(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","note_list":[]}`)
	out, _, err := execute(t, "", append(base, "notes", "create", "--to", "person:I1", "--text", "Evidence", "--result", "record")...)
	if err != nil || !strings.Contains(out, `"_class":"Note"`) || !strings.Contains(out, `"string":"Evidence"`) || strings.Contains(out, `"linked"`) {
		t.Fatalf("raw note creation did not return the native stored record: %s, %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "tasks", "create", "Find baptism", "--text", "Search register", "--result", "record")...)
	if err != nil || !strings.Contains(out, `"attribute_list"`) || !strings.Contains(out, `"note_list"`) {
		t.Fatalf("raw task creation returned a summary: %s, %v", out, err)
	}
	var task resource.Object
	if err := jsoninput.Decode([]byte(out), &task); err != nil {
		t.Fatal(err)
	}
	task["future"] = "keep"
	server.Seed(t, "sources", task)
	out, _, err = execute(t, "", append(base, "tasks", "list", "--result", "record", "--jq", ".records[] | .future")...)
	if err != nil || out != "\"keep\"\n" {
		t.Fatalf("raw task listing omitted full stored fields: %s, %v", out, err)
	}
}

func TestDiffAndPredicateKeepVerifiedWrites(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Before","future":"keep"}`)
	out, _, err := execute(t, "", append(base, "sources", "edit", "S1", "--set", "title=After", "--result", "diff")...)
	if err != nil || !strings.Contains(out, `"diff_complete":true`) || !strings.Contains(out, `"from":"Before"`) || !strings.Contains(out, `"to":"After"`) {
		t.Fatalf("missing verified diff: %s %v", out, err)
	}
	out, stderr, err := execute(t, "", append(base, "sources", "edit", "S1", "--set", "title=Final", "--jq", "false", "-e")...)
	if ExitCode(err) != 1 || out != "false\n" || !strings.Contains(stderr, `verified=true`) {
		t.Fatalf("write predicate lost receipt: %s %s %v", out, stderr, err)
	}
	out, stderr, err = execute(t, "", append(base, "sources", "get", "S1", "--jq", "empty", "-e")...)
	if ExitCode(err) != 4 || out != "" || stderr != "" {
		t.Fatalf("empty read predicate: %q %q %v", out, stderr, err)
	}
}

func TestRecordSelectionSupportsTextAndDocumentsFormatRequirements(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	out, _, err := execute(t, "", append(base, "sources", "get", "S1", "--result", "record", "--format", "text")...)
	if err != nil || !strings.Contains(out, "Register") {
		t.Fatal("record selection still bound to old raw formatting", out, err)
	}
	start := len(server.Requests())
	for _, flag := range []string{"-r", "-e"} {
		if _, _, err := execute(t, "", append(base, "sources", "get", "S1", "--format", "text", "--jq", ".title", flag)...); err == nil || !strings.Contains(err.Error(), "require --format json") {
			t.Fatal("format restriction unclear", flag, err)
		}
	}
	if len(server.Requests()) != start {
		t.Fatal("invalid formatter flags contacted server")
	}
}

func TestFailedWritePredicateKeepsCreatedHandleInTextError(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	out, diagnostic, err := execute(t, "", append(base, "notes", "create", "--text", "New evidence", "--jq", "false", "-e")...)
	notes := server.Records(resource.Notes)
	if len(notes) != 1 || ExitCode(err) != 1 || out != "false\n" {
		t.Fatal("write predicate changed execution or output", out, diagnostic, err)
	}
	if !strings.Contains(diagnostic, "affected: note:") || !strings.Contains(diagnostic, notes[0].Str("handle")) || !strings.Contains(diagnostic, "verified=true") {
		t.Fatal("default error lost created recovery handle", diagnostic)
	}
}

func TestDiffResultCoversTypedPersonAndEventEdits(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria"},"alternate_names":[{"_class":"Name","first_name":"Mary","surname_list":[]}],"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","description":"old"}`)
	items := executeImport(t, base, "people", "items", "I1", "--list", "alternate_names")
	selector := resource.List(items["records"])[0].Str("selector")
	for _, args := range [][]string{
		{"people", "edit-item", "I1", "--list", "alternate_names", "--select", selector, "--set", "first_name=Mary Ann"},
		{"people", "edit", "I1", "--given", "Marie"},
		{"events", "edit", "E1", "--description", "new"},
	} {
		result := executeImport(t, base, append(args, "--result", "diff")...)
		diff := resource.List(result["diff"])
		if result["diff_complete"] != true || len(diff) != 1 || len(resource.List(diff[0]["changes"])) == 0 {
			t.Fatal("diff mode lost per-record field changes", args, result)
		}
	}
}
