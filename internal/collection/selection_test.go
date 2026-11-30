package collection_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/rootsmagic"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestSelectionRetainsCitationMediaAndFamilyBoundaries(t *testing.T) {
	s, err := rootsmagic.Read(context.Background(), rootsmagicfake.New(t), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Extract(context.Background(), collection.Selection{People: []string{"person:1"}, MaxPeople: 50})
	if err != nil {
		t.Fatal(err)
	}
	if !b.Complete || len(b.Selected) != 1 || len(b.Boundaries) != 2 {
		t.Fatalf("selection expanded or dropped boundaries: %+v", b.Summary())
	}
	refs := map[string]bool{}
	for _, r := range b.Records {
		refs[r.Ref] = true
	}
	for _, ref := range []string{"person:1", "name:11", "name:12", "family:5", "event:7", "event:9", "citation:30", "source:20", "media:40", "media:41", "url:1", "place:8"} {
		if !refs[ref] {
			t.Fatalf("missing dependency %s", ref)
		}
	}
	if refs["person:2"] || refs["name:21"] {
		t.Fatal("boundary person's evidence entered selection")
	}
	if len(b.Boundaries[0].Names) != 1 || b.Boundaries[0].Names[0].Given != "Pat" || b.Boundaries[0].Names[0].Surname != "Example" {
		t.Fatal("boundary name components lost", b.Boundaries)
	}
	for _, l := range b.Links {
		if l.To == "media:40" && l.From != "citation:30" {
			t.Fatal("media ownership flattened")
		}
	}
	path := filepath.Join(t.TempDir(), "branch.json")
	data, _ := json.Marshal(b)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := collection.LoadBundle(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := json.Marshal(loaded)
	if !reflect.DeepEqual(data, again) {
		t.Fatal("bundle did not round-trip deterministically")
	}
	derived, err := loaded.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	media, _ := derived.Get("media:40")
	if _, ok := media.Raw["Thumbnail"].(collection.Blob); !ok {
		t.Fatal("BLOB tag lost")
	}
}

func TestSelectionHandlesHalfSiblingsCyclesAndExclusions(t *testing.T) {
	file := rootsmagicfake.New(t, `INSERT INTO PersonTable VALUES(4,0,'p4',''),(6,1,'p6',''),(7,0,'p7',''); INSERT INTO NameTable(NameID,OwnerID,Given,Surname,IsPrimary) VALUES(41,4,'Half','Sibling',1),(61,6,'Other','Parent',1),(71,7,'Other','Sibling',1); INSERT INTO FamilyTable VALUES(6,2,6,''),(7,7,3,''); INSERT INTO ChildTable VALUES(2,4,6,0,0,0),(3,1,7,0,0,0),(4,2,5,0,0,1);`)
	s, err := rootsmagic.Read(context.Background(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Extract(context.Background(), collection.Selection{People: []string{"person:1"}, Siblings: true, Ancestors: 20, MaxPeople: 50, Exclude: []string{"person:7"}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b.Selected, []string{"person:1", "person:2", "person:3", "person:4"}) {
		t.Fatalf("half sibling/cycle/exclusion: %v", b.Selected)
	}
	bounded, err := s.Extract(context.Background(), collection.Selection{People: []string{"person:1"}, Ancestors: 20, MaxPeople: 2})
	if err != nil {
		t.Fatal(err)
	}
	if bounded.Complete || len(bounded.Selected) != 2 {
		t.Fatal("max-people did not expose truncation")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = s.Extract(ctx, collection.Selection{People: []string{"person:1"}, MaxPeople: 50}); !errors.Is(err, context.Canceled) {
		t.Fatal("selection ignored cancellation")
	}
}
