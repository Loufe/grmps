package importplan

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/rootsmagic"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

// savedRootsMagicPerson extracts person:1 and its records from a RootsMagic
// file and reloads them from a saved bundle, as import commands do.
func savedRootsMagicPerson(t *testing.T, file string) *collection.Snapshot {
	t.Helper()
	s, err := rootsmagic.Read(t.Context(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	extracted, err := s.Extract(t.Context(), collection.Selection{People: []string{"person:1"}, MaxPeople: 10})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bundle.json")
	saved, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := collection.EncodeBundle(t.Context(), saved, extracted); err != nil {
		t.Fatal(err)
	}
	if err := saved.Close(); err != nil {
		t.Fatal(err)
	}
	bundle, err := collection.LoadBundle(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := bundle.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

// NameTable.NameType is an integer code; married names keep the Gramps type
// and codes without a Gramps equivalent become custom types. The names pass
// through a saved bundle before conversion.
func TestPreparedPersonConvertsRootsMagicNameTypes(t *testing.T) {
	file := rootsmagicfake.New(t, `INSERT INTO NameTable VALUES(13,1,'Alice','Maiden','Dr','','',4,0,1880,1950,'');`)
	snapshot := savedRootsMagicPerson(t, file)
	person, err := snapshot.Get("person:1")
	if err != nil {
		t.Fatal(err)
	}
	p := planner{s: snapshot, aliases: map[string]string{"person:1": "$person"}, namePaths: map[string]string{}}
	_, names, err := p.person(t.Context(), *person, &Match{Action: ActionCreate, Preserved: true})
	if err != nil || len(names) != 3 {
		t.Fatal("names not prepared", names, err)
	}
	types := map[string]string{}
	for _, name := range names {
		types[resource.NameText(name.Input)] = name.Input.Str("type")
	}
	if !names[0].Primary || types["Alice Example"] != "" || types["Alice Alternate"] != "Married Name" || types["Dr Alice Maiden"] != "Maiden" {
		t.Fatalf("RootsMagic name types = %v", types)
	}
}

// The evidence note keeping a citation association quality code names its
// source format and keeps its exact text, so a re-import finds the note an
// earlier import added instead of adding another.
func TestRootsMagicCitationQualityKeepsItsExactEvidenceText(t *testing.T) {
	s := savedRootsMagicPerson(t, rootsmagicfake.New(t))
	var link collection.Link
	for _, l := range s.Outgoing("event:7") {
		if l.Kind == "citation" {
			link = l
		}
	}
	owner, err := s.Get("event:7")
	if err != nil {
		t.Fatal(err)
	}
	citation, err := s.Get(link.To)
	if err != nil {
		t.Fatal(err)
	}
	p := planner{s: s, notes: map[string]bool{}, matches: map[string]*Match{}, aliases: map[string]string{"event:7": "$event", link.To: "$citation"}}
	if err := p.attachCitation(t.Context(), link, *owner, *citation, "$citation", "event:$event"); err != nil {
		t.Fatal(err)
	}
	texts := []string{}
	for _, op := range p.operations {
		if op.Type == "note" {
			texts = append(texts, op.Input.Obj("text").Str("string"))
		}
	}
	if !slices.Equal(texts, []string{"RootsMagic citation association quality code: 3 (source assessment retained; not converted to Gramps confidence)"}) {
		t.Fatal("citation quality evidence text changed", texts)
	}
}
