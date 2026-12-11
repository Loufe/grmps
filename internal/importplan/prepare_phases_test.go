package importplan

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func preparationMapping(t *testing.T, fake *grampsfake.Server, bundle collection.Bundle, records []Match) Mapping {
	t.Helper()
	server, tree, err := endpoint.Binding(t.Context(), fake.Client())
	if err != nil {
		t.Fatal(err)
	}
	return Mapping{Version: mappingVersion, Server: server, Tree: tree, SourceSHA256: bundle.Origin.SHA256, BundleSHA256: testBundleHash(t, bundle), Records: records}
}

func testBundleHash(t *testing.T, b collection.Bundle) string {
	t.Helper()
	hash, err := BundleHash(b)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestPrepareDeclaresEvidenceAndRejectsIncompleteOrConflictingMappings(t *testing.T) {
	for _, action := range []string{"create", "existing", "omit", "unresolved", "missing", "duplicate", "stale", "wrong tree"} {
		t.Run(action, func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "notes", `{"handle":"n","type":"General","text":{"string":"stored evidence"},"private":true,"unknown":{"keep":"evidence"}}`)
			bundle := collection.Bundle{Version: collection.BundleVersion, Origin: collection.Origin{Format: "test", SHA256: strings.Repeat("a", 64)}, Complete: true, Records: []collection.Record{{Ref: "note:1", Kind: "note", Label: "source note", Note: &collection.Note{Text: "incoming evidence"}}}}
			match := Match{Source: "note:1", Kind: "note", Action: Action(action)}
			if action == "existing" || action == "stale" {
				match.Action = "existing"
				match.Ref = "n"
				match.Snapshot = fake.Record(resource.Notes, "n")
			}
			if action == "stale" {
				match.Snapshot["unknown"] = resource.Object{"keep": "different"}
			}
			records := []Match{match}
			if action == "missing" {
				records = nil
			}
			if action == "duplicate" {
				records = []Match{{Source: "note:1", Kind: "note", Action: "omit"}, {Source: "note:1", Kind: "note", Action: "omit"}}
			}
			if action == "wrong tree" {
				records = []Match{{Source: "note:1", Kind: "note", Action: "omit"}}
			}
			mapping := preparationMapping(t, fake, bundle, records)
			if action == "wrong tree" {
				mapping.Tree = "other"
			}
			result, err := Prepare(t.Context(), fake.Client(), bundle, mapping, PrepareOptions{})
			valid := action == "create" || action == "existing" || action == "omit"
			if (err == nil) != valid {
				t.Fatal(action, result, err)
			}
			if action == "create" && (len(result.Operations) != 1 || result.Operations[0].Input["text"].(resource.Object).Str("string") != "incoming evidence") {
				t.Fatal("source evidence was not declared", result)
			}
			if action == "existing" && (len(result.Operations) != 1 || result.Operations[0].Ref != "n" || len(result.Operations[0].Input) != 0 || len(result.Guards) != 1) {
				t.Fatal("reuse overwrote facts or lost guard", result)
			}
			if action == "omit" && len(result.Operations) != 0 {
				t.Fatal("omitted evidence was declared", result)
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("preparation mutated tree", request)
				}
			}
		})
	}
}

func TestPrepareRejectsCreatingBoundaryPeople(t *testing.T) {
	fake := grampsfake.New(t)
	boundary := collection.Record{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}, Label: "Boundary"}
	bundle := collection.Bundle{Version: collection.BundleVersion, Origin: collection.Origin{SHA256: strings.Repeat("b", 64)}, Complete: true, Records: []collection.Record{}, Boundaries: []collection.Boundary{{Ref: "person:1", Person: boundary}}}
	mapping := preparationMapping(t, fake, bundle, []Match{{Source: "person:1", Kind: "person", Action: "create", Boundary: true}})
	if _, err := Prepare(t.Context(), fake.Client(), bundle, mapping, PrepareOptions{}); err == nil || !strings.Contains(err.Error(), "cannot be created") {
		t.Fatal("boundary created", err)
	}
	mapping.Records[0].Boundary = false
	if _, err := Prepare(t.Context(), fake.Client(), bundle, mapping, PrepareOptions{}); err == nil || !strings.Contains(err.Error(), "boundary flag") {
		t.Fatal("edited boundary flag accepted", err)
	}
	selected := collection.Bundle{Version: collection.BundleVersion, Origin: bundle.Origin, Complete: true, Records: []collection.Record{boundary}}
	mapping = preparationMapping(t, fake, selected, []Match{{Source: "person:1", Kind: "person", Action: "omit", Boundary: true}})
	if _, err := Prepare(t.Context(), fake.Client(), selected, mapping, PrepareOptions{}); err == nil || !strings.Contains(err.Error(), "boundary flag") {
		t.Fatal("selected person marked as boundary", err)
	}
}

func TestBaselineRebindsSourceIDsAndPreservesClearedPrimary(t *testing.T) {
	old := collection.Bundle{Version: collection.BundleVersion, Complete: true,
		Records: []collection.Record{{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}}, {Ref: "event:1", Kind: "event", Label: "Birth", Event: &collection.Event{}}},
		Links:   []collection.Link{{From: "person:1", To: "event:1", Kind: "event"}},
	}
	current := collection.Bundle{Version: collection.BundleVersion, Complete: true,
		Records: []collection.Record{{Ref: "person:2", Kind: "person", Person: &collection.Person{Gender: "unknown"}}, {Ref: "event:2", Kind: "event", Label: "Birth", Event: &collection.Event{}}, {Ref: "event:3", Kind: "event", Label: "Death", Event: &collection.Event{}}},
		Links:   []collection.Link{{From: "person:2", To: "event:2", Kind: "event"}, {From: "person:2", To: "event:3", Kind: "event"}},
	}
	previousSnapshot := resource.Object{"handle": "p", "birth_ref_index": json.Number("0"), "unknown": map[string]any{"evidence": "keep"}}
	baseline := PreviousImport{Bundle: old, Targets: []PreviousTarget{{Source: "person:1", Kind: "person", Handle: "p", Snapshot: previousSnapshot}}}
	neverSet := PreviousImport{Bundle: old, Targets: []PreviousTarget{{Source: "person:1", Kind: "person", Handle: "p", Snapshot: resource.Object{"handle": "p", "birth_ref_index": json.Number("-1")}}}}
	for _, test := range []struct {
		name     string
		previous *PreviousImport
		birth    string
	}{{"initial unset", nil, "event:2"}, {"deliberately cleared", &baseline, ""}, {"never set by previous import", &neverSet, "event:2"}} {
		t.Run(test.name, func(t *testing.T) {
			snapshot, err := current.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			person := Match{Source: "person:2", Kind: "person", Action: "existing", Ref: "p", Snapshot: resource.Object{"handle": "p", "birth_ref_index": json.Number("-1"), "death_ref_index": json.Number("-1")}}
			p := planner{s: snapshot, matches: map[string]*Match{"person:2": &person}, aliases: map[string]string{"event:2": "birth", "event:3": "death"}}
			if test.previous != nil {
				p.previousCollection, err = test.previous.Bundle.Snapshot()
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := p.loadBaseline(Mapping{Previous: test.previous}); err != nil {
				t.Fatal(err)
			}
			if test.previous == &baseline && (p.previousSources["person:2"] != "person:1" || !reflect.DeepEqual(p.previousSnapshots["person:2"], previousSnapshot)) {
				t.Fatal("baseline did not follow the target handle across changed source IDs", p.previousSources, p.previousSnapshots)
			}
			if err := p.selectPrimaryEvents(); err != nil {
				t.Fatal(err)
			}
			birth := test.birth
			if p.primaryEvents[person.Source]["birth"] != birth || p.primaryEvents[person.Source]["death"] != "event:3" || len(p.issues) != 0 {
				t.Fatal("cleared birth was restored or the new death claim was lost", p.primaryEvents, p.issues)
			}
		})
	}
}

func TestSourceLinkCorrectionRequiresAppliedBaseline(t *testing.T) {
	p := planner{options: PrepareOptions{CorrectLinks: []string{"parent:reviewed-key"}}}
	var prepared Prepared
	if err := p.prepareCorrections(Mapping{}, &prepared); err == nil || !strings.Contains(err.Error(), "prior applied source baseline") {
		t.Fatal("source-owned link correction accepted without an applied baseline", prepared, err)
	}
}

func TestPrepareLeavesTheCallerMappingUnchanged(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","type":"General","text":{"string":"stored evidence"}}`)
	bundle := collection.Bundle{Version: collection.BundleVersion, Origin: collection.Origin{Format: "test", SHA256: strings.Repeat("c", 64)}, Complete: true, Records: []collection.Record{{Ref: "note:1", Kind: "note", Label: "source note", Note: &collection.Note{Text: "incoming evidence"}}}}
	mapping := preparationMapping(t, fake, bundle, []Match{{Source: "note:1", Kind: "note", Action: "existing", Ref: "N1"}})
	original, err := json.Marshal(mapping)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Prepare(t.Context(), fake.Client(), bundle, mapping, PrepareOptions{})
	if err != nil || len(result.Mappings) != 1 || result.Mappings[0].Ref != "n" || result.Mappings[0].Snapshot.Str("gramps_id") != "N1" {
		t.Fatal("prepared mapping was not resolved", result.Mappings, err)
	}
	if after, err := json.Marshal(mapping); err != nil || string(after) != string(original) {
		t.Fatal("preparation rewrote the caller's mapping records", mapping.Records, err)
	}
}
