package cli

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestGenericMutationRunnerPreservesStoredData(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	server.SeedJSON(t, "people", editablePerson)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth"}`)
	before := server.Record(resource.People, "p1")
	runtime := write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	options := write.MutationInput{Kind: resource.People, Ref: "I123456789012", Sets: []string{"primary_name.first_name=Maria Anna", "gender=other"}}
	mutation, err := options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Mutate(context.Background(), mutation)
	if err != nil {
		t.Fatal(err)
	}
	stored := server.Record(resource.People, "p1")
	if stored.Obj("primary_name").Str("first_name") != "Maria Anna" || stored.Str("gender") != "3" || !reflect.DeepEqual(stored["future"], before["future"]) || !reflect.DeepEqual(stored.Obj("primary_name")["future"], before.Obj("primary_name")["future"]) || !reflect.DeepEqual(result.Record, stored) {
		t.Fatalf("lost stored data or readback: %v", stored)
	}
	requests := server.Requests()
	if calls := requestCalls(mutations(requests)); fmt.Sprint(calls) != "[PUT /api/people/p1]" || requests[len(requests)-1].Method != "PUT" {
		t.Fatalf("wrong mutation or response read back: %v", requests)
	}
	start := len(server.Requests())
	result, err = runtime.Mutate(context.Background(), mutation)
	if err != nil || len(result.Changes) != 0 || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("unchanged mutation wrote: %v, %v", result, err)
	}
}

func TestGenericCreateAcrossJSONRecordTypes(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		kind resource.Type
		sets []string
		want map[string]string
	}{
		{resource.People, []string{"primary_name.first_name=Maria", "gender=female"}, map[string]string{"primary_name.first_name": "Maria", "gender": "0"}},
		{resource.Families, []string{"type=Married"}, map[string]string{"type": "Married"}},
		{resource.Events, []string{"type=Birth", "description=Parish register"}, map[string]string{"type": "Birth", "description": "Parish register"}},
		{resource.Places, []string{"name.value=Sampletown", "place_type=City"}, map[string]string{"name.value": "Sampletown", "place_type": "City"}},
		{resource.Sources, []string{"title=Parish register", "author=Archive"}, map[string]string{"title": "Parish register", "author": "Archive"}},
		{resource.Citations, []string{"source_handle=S1", "page=12", "confidence=4"}, map[string]string{"source_handle": "s1", "page": "12", "confidence": "4"}},
		{resource.Repositories, []string{"name=Parish archive", "type=Archive"}, map[string]string{"name": "Parish archive", "type": "Archive"}},
		{resource.Notes, []string{"text.string=  Transcript\n", "type=Transcript", "format=1"}, map[string]string{"text.string": "  Transcript\n", "type": "Transcript", "format": "1"}},
		{resource.Tags, []string{"name=Research"}, map[string]string{"name": "Research"}},
	} {
		t.Run(test.kind.Name, func(t *testing.T) {
			server, base := recordServer(t)
			server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
			args := append(append([]string{}, base...), test.kind.Name, "create")
			for _, assignment := range test.sets {
				args = append(args, "--set", assignment)
			}
			out, _, err := execute(t, "", args...)
			if err != nil {
				t.Fatal(err)
			}
			var result resource.Object
			if err := jsoninput.Decode([]byte(out), &result); err != nil {
				t.Fatal(err)
			}
			stored := server.Record(test.kind, result.Obj("result").Str("handle"))
			if result["verified"] != true || stored == nil {
				t.Fatalf("creation not verified: %s", out)
			}
			for path, want := range test.want {
				parts, owner := strings.Split(path, "."), stored
				for _, part := range parts[:len(parts)-1] {
					owner = owner.Obj(part)
				}
				if got := owner.Str(parts[len(parts)-1]); got != want {
					t.Errorf("stored %s = %q, want %q", path, got, want)
				}
			}
		})
	}
}

func TestGenericInputPrecedencePreviewAndRawReadback(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Original","author":"Archive","future":9007199254740993}`)
	args := append(slices.Clone(base), "sources", "edit", "S1", "--input", "@-", "--set", "title=First", "--set", "title=Last")
	out, _, err := execute(t, `{"title":"Input","pubinfo":"1880"}`, append(args, "--dry-run")...)
	if err != nil || !strings.Contains(out, `"to":"Last"`) || !strings.Contains(out, `"to":"1880"`) || len(mutations(server.Requests())) != 0 {
		t.Fatalf("preview lost precedence or wrote: %v, %s", err, out)
	}
	out, _, err = execute(t, `{"title":"Input","pubinfo":"1880"}`, append(args, "--result", "record")...)
	if err != nil || !strings.Contains(out, `"title":"Last"`) || !strings.Contains(out, `"future":9007199254740993`) {
		t.Fatalf("raw readback lost data or precision: %v, %s", err, out)
	}
}

func TestGenericReferencesResolveBeforeWritingAndKeepMetadata(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","event_ref_list":[{"ref":"e1","role":"Witness","future":{"number":9007199254740993}}],"citation_list":[]}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1"}`)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	args := append(slices.Clone(base), "people", "edit", "I1", "--set", `event_ref_list=[{"ref":"E1","role":"Primary"}]`, "--set", `citation_list=["C1","c1"]`)
	if _, _, err := execute(t, "", args...); err != nil {
		t.Fatal(err)
	}
	person := server.Record(resource.People, "p1")
	refs := resource.List(person["event_ref_list"])
	if refs[0].Str("ref") != "e1" || refs[0].Str("role") != "Primary" || refs[0].Obj("future").Str("number") != "9007199254740993" || fmt.Sprint(person["citation_list"]) != "[c1]" {
		t.Fatalf("references or metadata lost: %v", person)
	}
	start := len(server.Requests())
	if _, _, err := execute(t, "", append(args, "--set", `citation_list=["C1","C999"]`)...); err == nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("missing target allowed a partial write: %v", err)
	}
}

// TestServerRejectedInputIsInvalidInput leaves types, codes and unknown fields
// to the server and maps its 400 to invalid input.
func TestServerRejectedInputIsInvalidInput(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","gender":1}`)
	server.Override("PUT /api/people/p1", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"Error while processing object: $.gender: 4 is greater than the maximum of 3"}`))
	})
	_, _, err := execute(t, "", append(append([]string{}, base...), "people", "edit", "I1", "--set", "gender=4")...)
	if ExitCode(err) != ExitUsage || len(mutations(server.Requests())) != 1 || server.Record(resource.People, "p1").Str("gender") != "1" {
		t.Fatal("server rejection lost its input category", err)
	}
}

func TestInvalidGenericInputMakesNoRequests(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	for _, args := range [][]string{
		{"people", "edit", "I1", "--set", "family_list=[]"},
		{"families", "edit", "F1", "--set", "mother_handle=I1"},
		{"families", "edit", "F1", "--set", "complete=1"},
		{"families", "create", "--input", `{"complete":1}`},
		{"people", "edit", "I1", "--set", "gender=1.0"},
		{"events", "create", "--input", `{"date":{"year":1900}}`},
		{"sources", "create", "--input", `{"handle":"s1"}`},
		{"notes", "create", "--input", `null`},
		{"notes", "create", "--input", `[]`},
		{"media", "edit", "O1", "--set", "checksum=forged"},
	} {
		if _, _, err := execute(t, "", append(append([]string{}, base...), args...)...); err == nil {
			t.Errorf("invalid input succeeded: %v", args)
		}
	}
	if len(server.Requests()) != 0 {
		t.Fatalf("invalid input made %d requests", len(server.Requests()))
	}
	media, _, err := New("test").Find([]string{"media", "create"})
	if err == nil && media.Name() == "create" {
		t.Fatal("binary upload was exposed as JSON creation")
	}
}
