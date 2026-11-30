package readers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
)

func TestCollectionReaderValidatesInputBeforeFormatDetection(t *testing.T) {
	directory := t.TempDir()
	if snapshot, err := Read(t.Context(), directory, collection.ReadOptions{}); snapshot != nil || !errors.Is(err, fileinput.ErrNotRegular) {
		t.Fatal("directory reached an adapter", snapshot, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if snapshot, err := Read(ctx, filepath.Join(directory, "missing"), collection.ReadOptions{}); snapshot != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled format detection inspected a path", snapshot, err)
	}
	path := filepath.Join(directory, "empty")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if snapshot, err := Read(t.Context(), path, collection.ReadOptions{}); snapshot != nil || err == nil || !strings.Contains(err.Error(), "empty collection") {
		t.Fatal("empty input reached an adapter", snapshot, err)
	}
}

func TestCollectionReaderDetectsGEDCOMByContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.rmtree")
	data := "0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @I1@ INDI\n1 NAME Test /Person/\n0 TRLR\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Read(t.Context(), path, collection.ReadOptions{})
	if err != nil || snapshot.Origin.Format != "gedcom" || snapshot.Origin.Bytes != int64(len(data)) {
		t.Fatal("content detection changed", snapshot, err)
	}
}

func TestCollectionReaderDetectsGrampsXMLByContent(t *testing.T) {
	data := "\ufeff\n<database xmlns=\"http://gramps-project.org/xml/1.7.2/\"><people><person handle=\"_p\" id=\"I1\"><name><first>Test</first><surname>Person</surname></name></person></people></database>\n"
	path := filepath.Join(t.TempDir(), "source.ged")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Read(t.Context(), path, collection.ReadOptions{})
	if err != nil || snapshot.Origin.Format != "gramps" || len(snapshot.Records) != 2 {
		t.Fatal(snapshot, err)
	}
}
