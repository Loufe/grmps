package contract_test

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestSupportingDuplicateContextContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Alice", "--surname", "Example")
	s.command(t, "", "people", "edit", person.Str("handle"), "--external-id", "ancestry:100:1030:200")
	place := s.written(t, "", "places", "create", "--title", "Example town")
	source := s.written(t, "", "sources", "create", "--title", "Example register", "--set", "author=Example archive", "--set", "pubinfo=Published 1850")
	event := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1879", "--place", place.Str("handle"), "--to", "person:"+person.Str("handle"), "--primary", "birth")
	s.command(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "42", "--to", "event:"+event.Str("handle"))
	db := rootsmagicfake.New(t, "UPDATE ChildTable SET RelMother=0;")
	branch := filepath.Join(t.TempDir(), "branch.json")
	s.command(t, "", "collection", "extract", db, "--person", "person:1", "--ancestors", "1", "--output", branch)
	path := filepath.Join(t.TempDir(), "mapping.json")
	s.command(t, "", "import", "match", branch, "--create-unmatched", "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, match := range mapping.Records {
		counts[string(match.Kind)] += len(match.SupportingCandidates)
		for _, candidate := range match.SupportingCandidates {
			if candidate.Record.Str("handle") != candidate.Handle || len(resource.List(candidate.Context["owners"])) == 0 {
				t.Fatal("native contextual ownership missing", candidate)
			}
			if match.Kind == "event" && dates.DateText(candidate.Record.Obj("date")) != "1879" {
				t.Fatal("competing native date lost", candidate)
			}
		}
	}
	if counts["source"] != 1 || counts["place"] != 1 || counts["event"] != 1 {
		t.Fatal("native supporting records not surfaced", counts)
	}
}
