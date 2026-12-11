package cli

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func seedListTargets(t *testing.T, server *grampsfake.Server) {
	server.Seed(t, "notes", resource.Object{"handle": "n1", "gramps_id": "N1"}, resource.Object{"handle": "n2", "gramps_id": "N2"}, resource.Object{"handle": "n3", "gramps_id": "N3"})
	server.Seed(t, "citations", resource.Object{"handle": "c1", "gramps_id": "C1"}, resource.Object{"handle": "c2", "gramps_id": "C2"})
	server.Seed(t, "tags", resource.Object{"handle": "t1", "name": "Existing"}, resource.Object{"handle": "t2", "name": "Research"})
}

func TestGenericHandleListOrderingResolutionAndIdempotence(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	seedListTargets(t, server)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria","citation_list":["c1"],"future":9007199254740993},"note_list":["n1"],"citation_list":["c1"],"tag_list":["t1"]}`)
	args := append(slices.Clone(base), "people", "edit", "I1", "--input", `{"citation_list":["C1"],"note_list":["N1"]}`,
		"--set", `note_list=["N1","N2"]`, "--remove", "note_list=N1", "--add", "note_list=N3",
		"--add", "citation_list=C2", "--add", "citation_list=c2", "--remove", "primary_name.citation_list=C1",
		"--add", "primary_name.citation_list=C2", "--add", "tag_list=t2")
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil || !strings.Contains(out, `"dry_run":true`) || len(mutations(server.Requests())) != 0 {
		t.Fatalf("list preview failed or wrote: %s, %v", out, err)
	}
	if _, _, err := execute(t, "", args...); err != nil {
		t.Fatal(err)
	}
	stored := server.Record(resource.People, "p1")
	if !reflect.DeepEqual(stored["note_list"], []any{"n2", "n3"}) || !reflect.DeepEqual(stored["citation_list"], []any{"c1", "c2"}) || !reflect.DeepEqual(stored.Obj("primary_name")["citation_list"], []any{"c2"}) || !reflect.DeepEqual(stored["tag_list"], []any{"t1", "t2"}) || stored.Obj("primary_name").Str("future") != "9007199254740993" {
		t.Fatalf("wrong ordering, reference resolution or metadata: %v", stored)
	}
	start := len(server.Requests())
	out, _, err = execute(t, "", args...)
	if err != nil || len(mutations(server.Requests()[start:])) != 0 || !strings.Contains(out, `"outcome":"unchanged"`) {
		t.Fatalf("idempotent list operations wrote: %s, %v", out, err)
	}
	for _, request := range server.Requests() {
		if strings.HasPrefix(request.Path, "/api/tags/") && request.Query.Has("gramps_id") {
			t.Fatal("tags were looked up using Gramps IDs")
		}
	}
}

func TestGenericListFailuresWriteNothing(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	seedListTargets(t, server)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register","note_list":["n1"]}`)
	for _, flags := range [][]string{
		{"--add", "note_list=N2", "--add", "note_list=N999"},
		{"--remove", "note_list=N999"},
		{"--add", "note_list=N2", "--remove", "note_list=n2"},
		{"--add", "tag_list=Research"},
	} {
		start := len(server.Requests())
		if _, _, err := execute(t, "", append(append(base, "sources", "edit", "S1"), flags...)...); err == nil || len(mutations(server.Requests()[start:])) != 0 {
			t.Fatalf("invalid targets wrote: %v, %v", flags, err)
		}
	}
	start := len(server.Requests())
	for _, flags := range [][]string{{"--add", "family_list=F1"}, {"--remove", "event_ref_list=E1"}, {"--add", "primary_name..citation_list=C1"}, {"--add", "citation_list="}} {
		if _, _, err := execute(t, "", append(append(base, "people", "edit", "I1"), flags...)...); err == nil {
			t.Fatalf("invalid list path succeeded: %v", flags)
		}
	}
	if len(server.Requests()) != start {
		t.Fatal("invalid list path contacted the server")
	}
}

func TestHandleListOnlyMutationsWithoutCobra(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	seedListTargets(t, server)
	runtime := write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	mutation, err := (write.MutationInput{Kind: resource.Sources, Adds: []string{"note_list=N2", "note_list=n2", "tag_list=t2"}}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Mutate(context.Background(), mutation)
	if err != nil || !reflect.DeepEqual(result.Record["note_list"], []any{"n2"}) || !reflect.DeepEqual(result.Record["tag_list"], []any{"t2"}) {
		t.Fatalf("list-only creation failed: %v, %v", result, err)
	}
	start := len(server.Requests())
	mutation, err = (write.MutationInput{Kind: resource.Sources, Ref: result.Record.Str("handle"), Removes: []string{"note_list=N1"}}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	result, err = runtime.Mutate(context.Background(), mutation)
	if err != nil || len(mutations(server.Requests()[start:])) != 0 || len(result.Changes) != 0 {
		t.Fatalf("absent removal was not idempotent: %v, %v", result, err)
	}
}
