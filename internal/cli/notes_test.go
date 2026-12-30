package cli

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestNoteAttachmentsBatchOnlyThePreflight(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	for _, id := range []string{"1", "2", "3"} {
		srv.Seed(t, "people", resource.Object{"handle": "p" + id, "gramps_id": "I" + id, "note_list": []any{}})
	}
	executeImport(t, base, "notes", "create", "--to", "person:I1", "--to", "person:I2", "--to", "person:I3", "--text", "Entry")
	batches, guards, writes := 0, 0, 0
	for _, r := range srv.Requests() {
		if r.Method == "GET" && r.Query.Get("handles") == "p1,p2,p3" {
			batches++
		}
		if strings.HasPrefix(r.Path, "/api/people/p") {
			switch r.Method {
			case "GET":
				guards++
			case "PUT":
				writes++
			}
		}
	}
	if batches != 1 || guards != 3 || writes != 3 {
		t.Fatalf("got %d batched reads, %d fresh reads and %d updates", batches, guards, writes)
	}
}

func TestNoteAttachmentBatchDetectsStaleOwnerBeforeCreating(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	srv.Seed(t, "people", resource.Object{"handle": "p1", "gramps_id": "I1"}, resource.Object{"handle": "p2", "gramps_id": "I2"})
	srv.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.URL.Query().Get("handles") == "p1,p2" {
			srv.Seed(t, "people", resource.Object{"handle": "p2", "gramps_id": "I2", "future": "concurrent"})
		}
		next(w, r)
	})
	_, _, err := execute(t, "", append(base, "notes", "create", "--to", "person:I1", "--to", "person:I2", "--text", "Entry")...)
	if err == nil || !strings.Contains(err.Error(), "future") || len(mutations(srv.Requests())) != 0 {
		t.Fatal("stale second owner did not stop the creation", err)
	}
}

func TestNoteCreateCreatesAndLinks(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	srv.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I0001","note_list":["old"],"big":9007199254740993}`)
	out, _, err := execute(t, "  Census shows two Marias.\n", append(base, "notes", "create", "--to", "person:I0001", "--to", "person:p1", "--text", "@-")...)
	if err != nil {
		t.Fatal(err)
	}
	created := srv.Records(resource.Notes)[0]
	updated := srv.Record(resource.People, "p1")
	if updated.Str("big") != "9007199254740993" {
		t.Fatal("update lost numeric precision")
	}
	if created["type"] != "Research" || created["text"].(map[string]any)["string"] != "  Census shows two Marias.\n" {
		t.Fatalf("incorrect note: %v", created)
	}
	if fmt.Sprint(updated["note_list"]) != "[old "+created.Str("handle")+"]" {
		t.Fatalf("note not appended: %v", updated["note_list"])
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil || result.Obj("result").Str("handle") != created.Str("handle") || result.Str("outcome") != "created" || result["verified"] != true || len(resource.List(result["affected"])) != 2 || fmt.Sprint(result.Obj("result")["linked"]) != "[person:I0001]" {
		t.Fatalf("unexpected output %s", out)
	}
	writes := len(mutations(srv.Requests()))
	_, _, err = execute(t, "", append(base, "notes", "create", "--to", "person:I0001", "--to", "person:I9999", "--text", "x")...)
	if err == nil || len(mutations(srv.Requests())) != writes {
		t.Fatalf("created a note despite a missing target: %v", err)
	}
	_, _, err = execute(t, "", append(base, "notes", "create", "--to", "I0001", "--text", "x")...)
	if err == nil || !strings.Contains(err.Error(), "TYPE:ID") {
		t.Fatalf("accepted a reference without a type: %v", err)
	}
}

func TestNoteCreateStylesAndInputPrecedence(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	input := `{"type":"Transcript","format":1,"text":{"string":"old","tags":[{"name":"Italic","value":null,"ranges":[[0,1]]}]}}`
	out, _, err := execute(t, "", append(base, "notes", "create", "--input", input,
		"--text", "first", "--set", "text.string=é界ab", "--preformatted=false", "--style", "bold=0:2",
		"--style", "link=2:4=https://example.org/?a=1&b=2", "--result", "record")...)
	if err != nil {
		t.Fatal(err)
	}
	var note resource.Object
	if err := jsoninput.Decode([]byte(out), &note); err != nil {
		t.Fatal(err)
	}
	if note.Str("type") != "Transcript" || note.Str("format") != "0" || note.Obj("text").Str("string") != "é界ab" {
		t.Fatalf("input or convenience precedence changed: %s", out)
	}
	tags := resource.List(note.Obj("text")["tags"])
	if len(tags) != 3 || tags[1]["value"] != nil || tags[0].Str("name") != "bold" || tags[0].Str("value") != "1" || tags[2].Str("value") != "https://example.org/?a=1&b=2" || fmt.Sprint(tags[0]["ranges"]) != "[[0 2]]" {
		t.Fatalf("styles changed: %s", out)
	}
	if len(mutations(server.Requests())) != 1 {
		t.Fatal("standalone note wrote attachments")
	}
	start := len(server.Requests())
	for _, args := range [][]string{
		{"--text", "é界", "--style", "bold=0:3"},
		{"--text", "x", "--style", "link=0:1"},
		{"--input", input, "--set", "text.string="},
		{"--input", "@-", "--text", "@-"},
		{"--text", "x", "--style", "bold=0:1=yes"},
	} {
		_, _, err := execute(t, "{}", append(append([]string{}, base...), append([]string{"notes", "create"}, args...)...)...)
		if err == nil || len(server.Requests()) != start {
			t.Fatalf("invalid note contacted server: %v", err)
		}
	}
}

func TestNoteCreateRunnerWithoutCobra(t *testing.T) {
	t.Parallel()
	server, _ := recordServer(t)
	options := write.NoteCreate{Text: new(" transcript\n"), Preformatted: new(true)}
	runtime := write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	run, err := options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	result, err := run(context.Background(), runtime)
	if err != nil || !result.Outcome.Verified || result.Record.Str("type") != "Research" {
		t.Fatalf("note runner: %v, %v", result, err)
	}
	note := server.Record(resource.Notes, result.Record.Str("handle"))
	if note.Str("format") != "1" || note.Obj("text").Str("string") != *options.Text {
		t.Fatalf("note format or whitespace changed: %v", note)
	}
}

func TestNoteAndTaskTextInputsPreserveWhitespace(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	srv.Seed(t, "people", resource.Object{"handle": "p1", "gramps_id": "I1", "note_list": []any{}})
	text := "\t  first line\n second line \n\n"
	file := filepath.Join(t.TempDir(), "transcript.txt")
	if err := os.WriteFile(file, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	commands := []struct {
		name string
		args []string
	}{
		{"note", []string{"notes", "create", "--to", "person:I1", "--type", "Transcript"}},
		{"task", []string{"tasks", "create", "Find transcript", "--subject", "person:I1"}},
	}
	for _, command := range commands {
		for _, input := range []struct{ name, value, stdin string }{
			{"inline", text, ""}, {"file", "@" + file, ""}, {"stdin", "@-", text},
		} {
			t.Run(command.name+"/"+input.name, func(t *testing.T) {
				args := append(append(append([]string{}, base...), command.args...), "--text", input.value, "--dry-run")
				out, _, err := execute(t, input.stdin, args...)
				if err != nil {
					t.Fatal(err)
				}
				var preview resource.Object
				if err := jsoninput.Decode([]byte(out), &preview); err != nil {
					t.Fatal(err)
				}
				var got string
				for _, step := range resource.List(preview["steps"]) {
					if step.Str("type") != "note" {
						continue
					}
					for _, change := range resource.List(step["changes"]) {
						if change.Str("field") == "text.string" {
							got = change.Str("to")
						}
					}
				}
				if got != text {
					t.Fatalf("input whitespace changed: got %q, want %q", got, text)
				}
			})
		}
		for _, empty := range []string{"", " \t\r\n\u2003"} {
			before := len(srv.Requests())
			args := append(append(append([]string{}, base...), command.args...), "--text", "@-", "--dry-run")
			_, _, err := execute(t, empty, args...)
			if err == nil || !strings.Contains(err.Error(), "empty") || len(srv.Requests()) != before {
				t.Fatalf("empty %s contacted the server or was accepted: %v", command.name, err)
			}
		}
	}
	if writes := mutations(srv.Requests()); len(writes) != 0 {
		t.Fatal("preview wrote", writes)
	}
}

func TestNoteShowReturnsCompleteText(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	text := strings.Repeat("Transcribed line. ", 20)
	server.Seed(t, "notes", resource.Object{"handle": "n1", "gramps_id": "N1", "type": "Transcript", "text": map[string]any{"string": text, "tags": []any{}}})
	shown := executeImport(t, base, "notes", "show", "N1")
	if shown.Str("text") != text || shown.Str("type") != "Transcript" {
		t.Fatalf("note view shortened or lost text: %v", shown)
	}
	many := executeImport(t, base, "notes", "show", "N1", "N1")
	if many.Str("count") != "2" || resource.List(many["records"])[1].Str("text") != text {
		t.Fatalf("several references lost the envelope: %v", many)
	}
}
