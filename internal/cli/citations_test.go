package cli

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
)

func TestCitationCreatePlansAndCombinesFactAttachments(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	server.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Other register"}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","citation_list":["old"],"primary_name":{"first_name":"Maria","citation_list":["name-old"],"future":9007199254740993},"future":"keep"}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","citation_list":[],"future":"event"}`)
	args := append(slices.Clone(base), "citations", "create", "--input", `{"source_handle":"S2","page":"Volume 2, page 12"}`, "--source", "S2", "--set", "source_handle=S1", "--set", "confidence=high", "--to", "person:I1", "--to", "person:p1", "--to", "person:I1/primary_name.citation_list", "--to", "event:E1")
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil {
		t.Fatal(err)
	}
	var preview resource.Object
	if err := jsoninput.Decode([]byte(out), &preview); err != nil {
		t.Fatal(err)
	}
	steps := resource.List(preview["steps"])
	if len(steps) != 3 || len(mutations(server.Requests())) != 0 || len(resource.List(steps[1]["changes"])) != 2 {
		t.Fatalf("preview did not combine person paths or wrote: %s", out)
	}
	out, _, err = execute(t, "", args...)
	if err != nil {
		t.Fatal(err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	handle := result.Obj("result").Str("handle")
	citation, person, event := server.Record(resource.Citations, handle), server.Record(resource.People, "p1"), server.Record(resource.Events, "e1")
	if citation.Str("source_handle") != "s1" || citation.Str("confidence") != "3" || citation.Str("page") != "Volume 2, page 12" || fmt.Sprint(person["citation_list"]) != "[old "+handle+"]" || fmt.Sprint(person.Obj("primary_name")["citation_list"]) != "[name-old "+handle+"]" || person.Obj("primary_name").Str("future") != "9007199254740993" || person.Str("future") != "keep" || event.Str("future") != "event" || fmt.Sprint(event["citation_list"]) != "["+handle+"]" {
		t.Fatalf("citation attachments lost evidence or metadata: %v, %v, %v", citation, person, event)
	}
	if fmt.Sprint(result.Obj("result")["linked"]) != "[person:I1 person:I1/primary_name.citation_list event:E1]" || len(mutations(server.Requests())) != 3 {
		t.Fatalf("duplicate targets or incorrect output: %s", out)
	}
	start := len(server.Requests())
	attach := append(slices.Clone(base), "citations", "attach", citation.Str("gramps_id"), "--to", "person:I1", "--to", "person:I1/primary_name.citation_list", "--to", "event:E1")
	out, _, err = execute(t, "", attach...)
	if err != nil || len(mutations(server.Requests()[start:])) != 0 || !strings.Contains(out, `"outcome":"unchanged"`) {
		t.Fatalf("repeated attachment wrote: %s, %v", out, err)
	}
}

func TestCitationAttachmentsResolveEverySubjectBeforeCreating(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1"}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","citation_list":[]}`)
	for _, args := range [][]string{
		{"--source", "S1", "--to", "person:I1", "--to", "person:I999"},
		{"--source", "S1", "--to", "person:I1/note_list"},
		{"--source", "S1", "--to", "person:I1/alternate_names.0.citation_list"},
		{"--source", "S999", "--to", "person:I1"},
		{"--to", "person:I1"},
	} {
		if _, _, err := execute(t, "", append(append(append([]string{}, base...), "citations", "create"), args...)...); err == nil || len(mutations(server.Requests())) != 0 {
			t.Fatalf("invalid subjects or source allowed creation: %v", err)
		}
	}
}

func TestCitationAttachRunnerAndPartialFailure(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1"}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","citation_list":[]}`)
	server.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","citation_list":[]}`)
	server.Override("PUT /api/people/p1", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		w.WriteHeader(http.StatusForbidden)
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	})
	runtime := write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	run, err := (write.CitationCreate{MutationInput: write.MutationInput{Kind: resource.Citations, Sets: []string{"source_handle=S1", "page=Page 12"}}, To: []string{"person:I1", "person:I2"}}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	_, err = run(context.Background(), runtime)
	if err == nil || !strings.Contains(err.Error(), "Completed: create citation") || !strings.Contains(err.Error(), "Not started: update person:I2") || len(server.Records(resource.Citations)) != 1 || len(server.Record(resource.People, "p1")["citation_list"].([]any)) != 0 || len(server.Record(resource.People, "p2")["citation_list"].([]any)) != 0 {
		t.Fatalf("partial failure lost recovery information or continued: %v", err)
	}
	citation := server.Records(resource.Citations)[0]
	server.Override("PUT /api/people/p1", nil)
	result, err := runtime.AttachCitation(context.Background(), write.CitationAttach{Ref: citation.Str("handle"), To: []string{"person:I1", "person:I2"}})
	if err != nil || !result.Outcome.Verified || len(server.Record(resource.People, "p2")["citation_list"].([]any)) != 1 || len(server.Records(resource.Citations)) != 1 {
		t.Fatalf("attachment recovery created a duplicate citation or failed: %v, %v", result, err)
	}
}

func TestCitationDetachKeepsCitationAndOtherEvidence(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s1"}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","citation_list":["old","c1"],"primary_name":{"citation_list":["c1"]}}`)
	result := executeImport(t, base, "citations", "detach", "C1", "--from", "person:I1")
	person := server.Record(resource.People, "p1")
	if fmt.Sprint(person["citation_list"]) != "[old]" || fmt.Sprint(person.Obj("primary_name")["citation_list"]) != "[c1]" || server.Record(resource.Citations, "c1") == nil || fmt.Sprint(result.Obj("result")["detached"]) != "[person:I1]" {
		t.Fatalf("detach changed the wrong evidence: %v %v", person, result)
	}
	start := len(server.Requests())
	if _, _, err := execute(t, "", append(base, "citations", "detach", "C1", "--from", "person:I1")...); err != nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("repeated detach wrote: %v", err)
	}
}
