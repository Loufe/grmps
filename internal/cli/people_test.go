package cli

import (
	"context"
	"fmt"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestPeopleCreateResolvesEvidenceAndVerifiesStoredPerson(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	srv.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C123456789012"}`)
	srv.SeedJSON(t, "citations", `{"handle":"name-citation","gramps_id":"C2"}`)
	args := []string{"people", "create", "--given", "Alex Jordan", "--surname", "Examford", "--gender", "MALE", "--alternate-name", "Jordan|Examford", "--citation", "C123456789012", "--citation", "C123456789012", "--name-citation", "name-citation"}
	out, _, err := execute(t, "", append(base, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	person := srv.Records(resource.People)[0]
	requests := requestCalls(srv.Requests())
	name := person.Obj("primary_name")
	if person.Str("gender") != "1" || name.Str("first_name") != "Alex Jordan" || fmt.Sprint(person["citation_list"]) != "[c1]" || fmt.Sprint(name["citation_list"]) != "[name-citation]" {
		t.Fatalf("wrong name/gender or evidence attached to the wrong record: %v", person)
	}
	if resource.List(name["surname_list"])[0].Str("surname") != "Examford" || resource.List(person["alternate_names"])[0].Str("first_name") != "Jordan" {
		t.Fatalf("name components lost: %v", person)
	}
	if !strings.Contains(out, `"gramps_id":"I0001"`) || !strings.Contains(out, `"verified":true`) || !strings.Contains(out, `"gender":"male"`) {
		t.Fatalf("missing concise verified result: %s", out)
	}
	if len(mutations(srv.Requests())) != 1 || requests[len(requests)-1] != "POST /api/people/" {
		t.Fatalf("creation preceded evidence checks, or read back its response: %v", requests)
	}

	start := len(srv.Requests())
	out, _, err = execute(t, "", append(append(base, args...), "--dry-run")...)
	if err != nil || len(srv.Records(resource.People)) != 1 || len(mutations(srv.Requests()[start:])) != 0 || !strings.Contains(out, `"dry_run":true`) {
		t.Fatalf("preview changed the tree: %v %v %s", err, requests, out)
	}
}

func TestPeopleCreateRunnerWithoutCobra(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	runtime := write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	options := write.PersonCreate{MutationInput: write.MutationInput{DryRun: true}, Given: new(" Maria "), Surname: new("Sample"), Gender: new("female"), Citations: []string{"C1", "c1"}}
	mutation, err := options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	preview, err := runtime.Mutate(context.Background(), mutation)
	if err != nil || writetest.Document(t, preview.Preview)["dry_run"] != true || len(server.Records(resource.People)) != 0 {
		t.Fatalf("runner preview failed or wrote a record: %v, %v", preview, err)
	}
	options.DryRun = false
	mutation, err = options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Mutate(context.Background(), mutation)
	if err != nil || !result.Outcome.Verified || writetest.Document(t, personCreateSummary(result)).Str("name") != "Maria Sample" {
		t.Fatalf("runner did not return a verified creation: %v, %v", result, err)
	}
	stored := server.Record(resource.People, result.Record.Str("handle"))
	if stored.Obj("primary_name").Str("first_name") != "Maria" || fmt.Sprint(stored["citation_list"]) != "[c1]" {
		t.Fatalf("runner lost normalization or duplicate evidence handling: %v", stored)
	}
	before := len(server.Requests())
	options.Gender = new("unsupported")
	if _, err := options.Prepare(); err == nil || len(server.Requests()) != before {
		t.Fatal("invalid runner input contacted the server")
	}
}

func TestPeopleCreateRejectsInvalidInputBeforeWriting(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	base = append(base, "people", "create")
	for _, args := range [][]string{
		{},
		{"--given", "Maria", "--gender", "unsupported"},
		{"--given", "Maria", "--alternate-name", "Mary Sample"},
		{"--surname", "Sample", "--name-citation", "C9999"},
	} {
		if _, _, err := execute(t, "", append(base, args...)...); err == nil {
			t.Fatalf("invalid input succeeded: %v", args)
		}
	}
	if writes := len(mutations(srv.Requests())); writes != 0 {
		t.Fatalf("invalid input caused %d writes", writes)
	}
}

func TestPeopleCreateInputAndConvenienceFlagsPreserveUnspecifiedNameFields(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	input := `{"gender":1,"primary_name":{"first_name":"Maria","type":"Married Name","suffix":"Jr","surname_list":[{"surname":"Sample","primary":true}]}}`
	args := append(slices.Clone(base), "people", "create", "--input", input, "--given", "Mary", "--gender", "unknown", "--set", "primary_name.first_name=Maria Anna", "--result", "record")
	out, _, err := execute(t, "", args...)
	if err != nil {
		t.Fatal(err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	name := result.Obj("primary_name")
	if result.Str("gender") != "2" || name.Str("first_name") != "Maria Anna" || name.Str("type") != "Married Name" || name.Str("suffix") != "Jr" || resource.List(name["surname_list"])[0].Str("surname") != "Sample" {
		t.Fatalf("input/flags/set precedence lost unspecified name fields: %v", result)
	}
	if len(server.Records(resource.People)) != 1 {
		t.Fatal("creation was replayed")
	}
	out, _, err = execute(t, "", append(base, "people", "create", "--input", input, "--given", "", "--result", "record")...)
	if err != nil || !strings.Contains(out, `"first_name":""`) || !strings.Contains(out, `"surname":"Sample"`) {
		t.Fatalf("explicit empty flag was ignored: %s, %v", out, err)
	}
}
