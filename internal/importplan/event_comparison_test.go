package importplan

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/grampsxml"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func comparisonXML(t *testing.T, role, privacy string) collection.Bundle {
	t.Helper()
	return readXMLBundle(t, fmt.Sprintf(`<database xmlns="http://gramps-project.org/xml/1.7.2/"><events><event handle="e"><type>Birth</type><dateval val="1880"/></event></events><people><person handle="alice"><eventref hlink="e" role="%s" %s/></person><person handle="pat"><eventref hlink="e" role="Primary"/></person></people></database>`, role, privacy), "person:alice", "person:pat")
}

// readXMLBundle extracts the people of a synthetic Gramps XML export.
func readXMLBundle(t *testing.T, xml string, people ...string) collection.Bundle {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.gramps")
	if err := os.WriteFile(path, []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := grampsxml.Read(t.Context(), path, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Extract(t.Context(), collection.Selection{People: people, MaxPeople: 10})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// compareAppliedImport compares current with a baseline whose records were
// all imported as existing targets of the same kind.
func compareAppliedImport(t *testing.T, fake *grampsfake.Server, before, current collection.Bundle) *Comparison {
	t.Helper()
	baseline, err := ComparisonBaseline(before)
	if err != nil {
		t.Fatal(err)
	}
	previous := PreviousImport{Bundle: baseline, BundleSHA256: testBundleHash(t, baseline)}
	matches := []Match{}
	for _, r := range before.Records {
		kind := planmodel.Kind(r.Kind)
		if !kind.Valid() {
			continue
		}
		handle := OperationKey(r.Ref)
		native := resource.Object{"handle": handle, "gramps_id": handle}
		if r.Kind == "event" {
			native["type"] = "Birth"
		}
		fake.Seed(t, kind.Type().Name, native)
		snapshot := fake.Record(kind.Type(), handle)
		previous.Targets = append(previous.Targets, PreviousTarget{Source: r.Ref, Kind: kind, Handle: handle, Snapshot: snapshot})
		matches = append(matches, Match{Source: r.Ref, Kind: kind, Action: ActionExisting, Ref: handle, Snapshot: snapshot})
	}
	report, err := CompareImports(t.Context(), fake.Client(), current, previous, matches)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func TestSourceComparisonReportsXMLParticipationCorrections(t *testing.T) {
	for _, tc := range []struct{ name, role, privacy string }{{"role", "Witness", ""}, {"privacy", "Primary", `priv="1"`}} {
		t.Run(tc.name, func(t *testing.T) {
			fake := grampsfake.New(t)
			report := compareAppliedImport(t, fake, comparisonXML(t, "Primary", ""), comparisonXML(t, tc.role, tc.privacy))
			found := false
			for _, change := range report.Changes {
				if change.Source == "person:alice" && len(change.SourceChanges) > 0 && change.ReviewRequired {
					found = true
				}
			}
			if !found {
				t.Fatal("source participation correction was hidden", report)
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("comparison wrote a correction without review", request)
				}
			}
		})
	}
}

func TestOldInterpretationsCannotBeImportedOrCompared(t *testing.T) {
	current := comparisonXML(t, "Primary", "")
	old := current
	old.Version = 1
	fake := grampsfake.New(t)
	if _, err := MatchCollection(t.Context(), fake.Client(), old, nil, MatchOptions{}); err == nil || !strings.Contains(err.Error(), "re-extract") {
		t.Fatal("old input was interpreted using new semantics", err)
	}
	if _, err := Prepare(t.Context(), fake.Client(), old, Mapping{}, PrepareOptions{}); err == nil || !strings.Contains(err.Error(), "re-extract") {
		t.Fatal("old input reached native preparation", err)
	}
	previous := PreviousImport{Bundle: old, BundleSHA256: testBundleHash(t, old)}
	if _, err := CompareImports(t.Context(), fake.Client(), current, previous, nil); err == nil || !strings.Contains(err.Error(), "baseline version") {
		t.Fatal("erased old baseline metadata was guessed", err)
	}
	if len(fake.Requests()) != 0 {
		t.Fatal("unsupported interpretations reached the server", fake.Requests())
	}
}
