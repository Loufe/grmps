package collection_test

import (
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func TestBuilderIndexesRecordsAndKeepsTheFirstLimitError(t *testing.T) {
	s := collection.NewSnapshot(collection.Origin{Format: "synthetic"})
	b := collection.NewBuilder(s, collection.Limits{Records: 2, Links: 1})
	person := b.Add(collection.Record{Ref: "person:1", Kind: "person"})
	b.Add(collection.Record{Ref: "name:1", Kind: "name"})
	if !b.Update(person, func(r *collection.Record) { r.Label = "Ada Example" }) || b.Update("person:2", func(*collection.Record) { t.Fatal("updated a missing record") }) || b.Err() != nil {
		t.Fatal("unexpected update or limit error")
	}
	if r, ok := b.Lookup(person); !ok || r.Label != "Ada Example" {
		t.Fatalf("lookup = %+v, %v", r, ok)
	}
	if _, ok := b.Lookup("person:2"); ok {
		t.Fatal("looked up a missing record")
	}
	b.Link(collection.Link{From: person, To: "name:1", Kind: "name"})
	b.Warn("synthetic", "", person, "synthetic warning")
	if s.Complete || len(s.Diagnostics) != 1 || s.Records[0].Label != "Ada Example" {
		t.Fatalf("warning or label not recorded: %+v", s)
	}
	b.Add(collection.Record{Ref: "name:2", Kind: "name"})
	b.Link(collection.Link{From: person, To: "name:2", Kind: "name"})
	if err := b.Err(); err == nil || err.Error() != "synthetic collection has more than 2 records" {
		t.Fatalf("first limit error = %v", err)
	}
	if _, err := b.Snapshot(); err == nil {
		t.Fatal("snapshot ignored the limit error")
	}
}

func TestBuilderSnapshotIndexesLinks(t *testing.T) {
	s := collection.NewSnapshot(collection.Origin{Format: "synthetic"})
	b := collection.NewBuilder(s, collection.Limits{Records: 10, Links: 10})
	person := b.Add(collection.Record{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}})
	b.Link(collection.Link{From: person, To: "name:9", Kind: "name"})
	indexed, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if indexed.Complete || len(indexed.Outgoing(person)) != 1 || indexed.Diagnostics[0].Code != "missing_reference" {
		t.Fatalf("snapshot = %+v", indexed)
	}
}

func TestIndexRejectsMisplacedTypedFacts(t *testing.T) {
	person := collection.Record{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "female"}}
	name := collection.Record{Ref: "name:1", Kind: "name", Name: &collection.Name{Given: "Ada"}}
	for _, test := range []struct {
		name    string
		records []collection.Record
		links   []collection.Link
		want    string
	}{
		{"missing typed person", []collection.Record{{Ref: "person:1", Kind: "person"}}, nil, "person record person:1 has no typed person"},
		{"typed fact on another kind", []collection.Record{{Ref: "note:1", Kind: "note", Note: &collection.Note{}, Event: &collection.Event{}}}, nil, "note record note:1 has a typed event"},
		// A duplicate's typed facts go to the first record, so the duplicate
		// is reported rather than its missing facts.
		{"duplicate before typed facts", []collection.Record{person, {Ref: "person:1", Kind: "person"}}, nil, "duplicate source reference person:1"},
		{"link metadata on another kind", []collection.Record{person, name}, []collection.Link{{From: "person:1", To: "name:1", Kind: "name", Event: &collection.EventLink{Role: "Primary"}}}, "name link person:1 -> name:1 has typed event metadata"},
		{"link to another kind", []collection.Record{person, name}, []collection.Link{{From: "name:1", To: "person:1", Kind: "name"}}, "name link name:1 -> person:1 refers to a person record"},
		{"event link to another kind", []collection.Record{person, name}, []collection.Link{{From: "person:1", To: "name:1", Kind: "event"}}, "event link person:1 -> name:1 refers to a name record"},
		{"family member of another kind", []collection.Record{{Ref: "family:1", Kind: "family"}, name}, []collection.Link{{From: "family:1", To: "name:1", Kind: "child"}}, "child link family:1 -> name:1 refers to a name record"},
		{"repository address link without an address", []collection.Record{person, {Ref: "repository:1", Kind: "repository"}}, []collection.Link{{From: "person:1", To: "repository:1", Kind: "address"}}, "address link person:1 -> repository:1 refers to a repository record without an address"},
		{"unlabelled quality code", []collection.Record{person, {Ref: "citation:1", Kind: "citation", Citation: &collection.Citation{}}}, []collection.Link{{From: "person:1", To: "citation:1", Kind: "citation", Citation: &collection.CitationLink{Quality: 3}}}, "citation link person:1 -> citation:1 has a quality code without a label"},
	} {
		s := &collection.Snapshot{Records: test.records, Links: test.links}
		if err := s.Index(); err == nil || err.Error() != test.want {
			t.Errorf("%s: %v, want %q", test.name, err, test.want)
		}
	}
}
