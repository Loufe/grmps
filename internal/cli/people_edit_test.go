package cli

import (
	"context"
	"fmt"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestPeopleEditRunnerUsesSharedMutationsWithoutCobra(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	server.SeedJSON(t, "people", editablePerson)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth"}`)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	before := server.Record(resource.People, "p1")
	runtime := write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	options := write.PersonEdit{Generic: write.MutationInput{Ref: "I123456789012", DryRun: true}, Surname: new("Examfard"), Gender: new("other"), RemoveAliases: []string{"Jordan|Examford"}, NameCitations: []string{"C1"}}
	run, err := options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	result, err := run(context.Background(), runtime)
	if err != nil || writetest.Document(t, result.Preview)["dry_run"] != true || len(mutations(server.Requests())) != 0 {
		t.Fatalf("runner preview failed or wrote: %v, %v", result, err)
	}
	options.Generic.DryRun = false
	run, err = options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	result, err = run(context.Background(), runtime)
	if err != nil {
		t.Fatal(err)
	}
	stored := server.Record(resource.People, "p1")
	if !reflect.DeepEqual(result.Record, stored) || stored.Str("gender") != "3" || !reflect.DeepEqual(stored["future"], before["future"]) || !reflect.DeepEqual(resource.List(stored["alternate_names"])[0], resource.List(before["alternate_names"])[1]) || resource.List(stored.Obj("primary_name")["surname_list"])[1].Str("future") != "9007199254740993" {
		t.Fatalf("runner lost metadata, the retained alias or verified readback: %v", stored)
	}
	start := len(server.Requests())
	if _, err := run(context.Background(), runtime); err != nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("repeated runner edit wrote: %v", err)
	}
	start = len(server.Requests())
	options.Gender = new("bad")
	if _, err := options.Prepare(); err == nil || len(server.Requests()) != start {
		t.Fatal("invalid direct runner input contacted the server")
	}
}

const editablePerson = `{
  "handle":"p1", "gramps_id":"I123456789012", "change":7, "gender":2,
  "primary_name":{
    "first_name":"Alex", "type":"Birth Name", "suffix":"Jr",
    "surname_list":[
      {"surname":"Maternal", "primary":false, "origintype":"Patronymic"},
      {"surname":"Examford", "primary":true, "prefix":"de", "connector":"y", "future":9007199254740993}
    ],
    "citation_list":["name-old"], "note_list":["n1"], "future":{"script":"original"}
  },
  "alternate_names":[
    {"first_name":"Jordan", "surname_list":[{"surname":"Examford", "primary":true}], "type":"Also Known As", "citation_list":["alt-evidence"], "future":"keep"},
    {"first_name":"Jordie", "surname_list":[{"surname":"Examford"}], "type":"Nickname"}
  ],
  "citation_list":["old", "keep"], "note_list":["n1"],
  "event_ref_list":[{"ref":"e1", "role":"Primary", "future":"event metadata"}],
  "family_list":["f1"], "parent_family_list":["f2"],
  "birth_ref_index":0, "death_ref_index":-1, "private":true,
  "future":{"count":9007199254740993,"list":[{"nested":"keep"}]}
}`

func newPeopleEditFixture(t *testing.T, payload string) (*grampsfake.Server, []string) {
	t.Helper()
	srv, base := recordServer(t)
	srv.SeedJSON(t, "people", payload)
	srv.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth"}`)
	for id, handle := range map[string]string{"C1": "new", "C2": "old", "C3": "name-new", "C4": "name-old", "C5": "keep"} {
		srv.Seed(t, "citations", resource.Object{"handle": handle, "gramps_id": id})
	}
	return srv, append(base, "people", "edit")
}

func TestPeopleEditPreservesCompleteRecordAndSeparatesEvidence(t *testing.T) {
	t.Parallel()
	f, base := newPeopleEditFixture(t, editablePerson)
	before := f.Record(resource.People, "p1")
	args := []string{"I123456789012", "--given", "Alex Jordan", "--surname", "Examfard", "--gender", "male",
		"--alternate-name", "Alex J|Examfard", "--alternate-name", "Alex J|Examfard", "--remove-alternate-name", "Jordie|Examford",
		"--citation", "C1", "--citation", "new", "--remove-citation", "C2", "--name-citation", "name-new", "--remove-name-citation", "C4"}
	out, _, err := execute(t, "", append(base, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	record := f.Record(resource.People, "p1")
	requests := requestCalls(f.Requests())
	name := record.Obj("primary_name")
	parts := resource.List(name["surname_list"])
	if name.Str("first_name") != "Alex Jordan" || record.Str("gender") != "1" || parts[1].Str("surname") != "Examfard" {
		t.Fatalf("selected fields were not updated: %v", record)
	}
	if parts[1].Str("prefix") != "de" || parts[1].Str("connector") != "y" || parts[1].Str("future") != "9007199254740993" || !reflect.DeepEqual(parts[0], resource.List(before.Obj("primary_name")["surname_list"])[0]) {
		t.Fatalf("compound surname metadata changed: %v", parts)
	}
	for _, key := range []string{"type", "suffix", "note_list", "future"} {
		if !reflect.DeepEqual(name[key], before.Obj("primary_name")[key]) {
			t.Fatalf("primary name field %s changed", key)
		}
	}
	for _, key := range []string{"note_list", "event_ref_list", "family_list", "parent_family_list", "birth_ref_index", "death_ref_index", "private", "future"} {
		if !reflect.DeepEqual(record[key], before[key]) {
			t.Fatalf("unselected field %s changed: %v", key, record[key])
		}
	}
	if fmt.Sprint(record["citation_list"]) != "[keep new]" || fmt.Sprint(name["citation_list"]) != "[name-new]" {
		t.Fatalf("evidence was replaced or attached at the wrong level: %v", record)
	}
	aliases := resource.List(record["alternate_names"])
	if len(aliases) != 2 || !reflect.DeepEqual(aliases[0], resource.List(before["alternate_names"])[0]) || aliases[1].Str("first_name") != "Alex J" {
		t.Fatalf("aliases or their evidence changed unexpectedly: %v", aliases)
	}
	if writes := requestCalls(mutations(f.Requests())); fmt.Sprint(writes) != "[PUT /api/people/p1]" || requests[len(requests)-1] != "PUT /api/people/p1" {
		t.Fatalf("wrong update or response read back: %v", requests)
	}
	if !strings.Contains(out, `"verified":true`) || !strings.Contains(out, `"outcome":"updated"`) || !strings.Contains(out, `"primary_name.first_name"`) || strings.Contains(out, "9007199254740993") {
		t.Fatalf("expected concise verified fields: %s", out)
	}
}

func TestPeopleEditPreviewAndUnchangedEditsNeverWrite(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"p1", "--surname", "Examfard", "--dry-run"},
		{"I123456789012", "--gender", "unknown", "--given", "Alex", "--surname", "Examford"},
		{"I123456789012", "--alternate-name", "Jordan|Examford", "--citation", "C5", "--remove-alternate-name", "Absent|Name"},
		{"I123456789012", "--given", "Alex", "--dry-run"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f, base := newPeopleEditFixture(t, editablePerson)
			before := f.Record(resource.People, "p1")
			out, _, err := execute(t, "", append(base, args...)...)
			if err != nil || len(mutations(f.Requests())) != 0 || !reflect.DeepEqual(before, f.Record(resource.People, "p1")) {
				t.Fatalf("preview/unchanged edit mutated the tree: %v, %v, %s", err, requestCalls(f.Requests()), out)
			}
			if slices.Contains(args, "--dry-run") {
				if !strings.Contains(out, `"dry_run":true`) {
					t.Fatalf("missing preview: %s", out)
				}
				if args[0] == "p1" && (!strings.Contains(out, `"field":"primary_name.surname_list"`) || !strings.Contains(out, `"Examfard"`) || !strings.Contains(out, `"from"`)) {
					t.Fatalf("preview omitted the intended surname change: %s", out)
				}
			} else if !strings.Contains(out, `"outcome":"unchanged"`) || !strings.Contains(out, `"changed":[]`) {
				t.Fatalf("unchanged result unclear: %s", out)
			}
		})
	}
}

func TestPeopleEditRejectsInvalidChangesBeforeWriting(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"I123456789012"},
		{"I123456789012", "--dry-run"},
		{"I123456789012", "--gender", "unsupported"},
		{"I123456789012", "--alternate-name", "Malformed"},
		{"I123456789012", "--alternate-name", "Mary|Sample", "--remove-alternate-name", "Mary|Sample"},
		{"I123456789012", "--given", "Jordan", "--citation", "C9999"},
		{"I123456789012", "--citation", "C1", "--remove-citation", "new"},
		{"I123456789012", "--name-citation", "C3", "--remove-name-citation", "name-new"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f, base := newPeopleEditFixture(t, editablePerson)
			if _, _, err := execute(t, "", append(base, args...)...); err == nil || len(mutations(f.Requests())) != 0 {
				t.Fatalf("invalid edit was allowed: %v, %v", err, requestCalls(f.Requests()))
			}
		})
	}
}

func TestPeopleEditHandlesEmptyNamesAndAmbiguousAliasRemoval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, person string
		args         []string
		wantError    string
	}{
		{"add first surname", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Mary","surname_list":[]}}`, []string{"--surname", "Sample"}, ""},
		{"empty surname unchanged", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Mary","surname_list":[]}}`, []string{"--surname", ""}, ""},
		{"cleared given", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Mary","surname_list":[{"surname":"Sample"}]}}`, []string{"--given", ""}, ""},
		{"nameless rejected", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Mary","surname_list":[]}}`, []string{"--given", ""}, "must retain"},
		{"malformed surnames", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Mary","surname_list":["unknown"]}}`, []string{"--surname", "Sample"}, "must be an object"},
		{"ambiguous aliases", `{"handle":"p1","gramps_id":"I1","alternate_names":[{"first_name":"Mary","surname_list":[]},{"first_name":"Mary","surname_list":[],"type":"Custom"}]}`, []string{"--remove-alternate-name", "Mary|"}, "matches 2 names"},
		{"missing links unchanged", `{"handle":"p1","gramps_id":"I1"}`, []string{"--remove-citation", "C1", "--remove-alternate-name", "Missing|Name"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, base := newPeopleEditFixture(t, tc.person)
			out, _, err := execute(t, "", append(base, append([]string{"I1"}, tc.args...)...)...)
			switch {
			case tc.wantError != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || len(mutations(f.Requests())) != 0 {
					t.Fatalf("invalid name edit did not stop: %v, %v", err, requestCalls(f.Requests()))
				}
			case err != nil:
				t.Fatal(err)
			case strings.HasSuffix(tc.name, "unchanged") && (len(mutations(f.Requests())) != 0 || !strings.Contains(out, `"outcome":"unchanged"`)):
				t.Fatalf("empty/absent value was rewritten: %v %s", requestCalls(f.Requests()), out)
			case tc.name == "add first surname" && resource.List(f.Record(resource.People, "p1").Obj("primary_name")["surname_list"])[0].Str("surname") != "Sample":
				t.Fatalf("surname was not added: %v", f.Record(resource.People, "p1"))
			}
		})
	}
}

func TestPeopleEditStopsIfAnotherEditArrivesBeforePUT(t *testing.T) {
	t.Parallel()
	f, base := newPeopleEditFixture(t, editablePerson)
	// Each read is followed by another edit.
	f.Override("GET /api/people/p1", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		record := f.Record(resource.People, "p1")
		record.Obj("future")["another_edit"] = true
		f.Seed(t, "people", record)
		next(w, r)
	})
	_, _, err := execute(t, "", append(base, "I123456789012", "--given", "Jordan")...)
	if err == nil || !strings.Contains(err.Error(), "changed since it was read") || len(mutations(f.Requests())) != 0 {
		t.Fatalf("overwrote another change: %v, %v", err, requestCalls(f.Requests()))
	}
}

// A compressing proxy can alter the ETag of a compressed response, so the
// read whose ETag becomes If-Match asks for none.
func TestPeopleEditReadsTheValidatorUncompressed(t *testing.T) {
	t.Parallel()
	f, base := newPeopleEditFixture(t, editablePerson)
	var plain atomic.Int32
	f.Override("GET /api/people/p1", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if len(r.URL.Query()) == 0 {
			plain.Add(1)
			if r.Header.Get("Accept-Encoding") != "identity" {
				t.Error("validator read accepts compression", r.Header.Get("Accept-Encoding"))
			}
		}
		next(w, r)
	})
	if _, _, err := execute(t, "", append(base, "I123456789012", "--given", "Jordan")...); err != nil || plain.Load() == 0 {
		t.Fatal("edit failed or read no validator", err, plain.Load())
	}
}

func TestPeopleEditIsRefusedIfAnotherEditArrivesAfterItsRead(t *testing.T) {
	t.Parallel()
	f, base := newPeopleEditFixture(t, editablePerson)
	f.Override("PUT /api/people/p1", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		record := f.Record(resource.People, "p1")
		record.Obj("future")["another_edit"] = true
		f.Seed(t, "people", record)
		next(w, r)
	})
	_, _, err := execute(t, "", append(base, "I123456789012", "--given", "Jordan")...)
	stored := f.Record(resource.People, "p1")
	if err == nil || !strings.Contains(err.Error(), "changed since it was read; the server refused the update") || ExitCode(err) != ExitConflict || stored.Obj("future")["another_edit"] != true || stored.Obj("primary_name").Str("first_name") != "Alex" {
		t.Fatalf("overwrote another change: %v, %v", err, stored)
	}
}
