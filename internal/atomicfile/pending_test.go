package atomicfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writePending(t *testing.T, path, text string) *Pending {
	t.Helper()
	pending, err := NewPending(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pending.Cleanup(); err != nil {
			t.Error(err)
		}
	})
	if _, err := io.WriteString(pending, text); err != nil {
		t.Fatal(err)
	}
	return pending
}

func assertEntries(t *testing.T, dir string, want int) {
	t.Helper()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != want {
		t.Fatal("unexpected directory entries", entries, err)
	}
}

func TestPendingCleanupRemovesUnpublishedOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output")
	pending := writePending(t, path, "partial")
	if filepath.Dir(pending.Name()) != dir || pending.Name() == path {
		t.Fatal("temporary file is not a sibling of the destination", pending.Name())
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("destination visible before publication", err)
	}
	for range 2 {
		if err := pending.Cleanup(); err != nil {
			t.Fatal(err)
		}
	}
	assertEntries(t, dir, 0)
	if err := pending.Commit(); err == nil {
		t.Fatal("published a cleaned-up file")
	}
	assertEntries(t, dir, 0)
}

func TestPendingCommitPublishesPrivateFileOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output")
	pending := writePending(t, path, "complete")
	if err := pending.Commit(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "complete" {
		t.Fatal(string(data), err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("private permissions", info, err)
	}
	if err := pending.Commit(); err == nil {
		t.Fatal("published a pending file twice")
	}
	if err := pending.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "complete" {
		t.Fatal("cleanup after publication changed the destination", string(data), err)
	}
	assertEntries(t, dir, 1)
}

func TestPendingCommitRefusesToReplaceAndKeepsCapture(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output")
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	pending := writePending(t, path, "capture")
	if err := pending.Commit(); !errors.Is(err, os.ErrExist) {
		t.Fatal("replaced or hid an existing destination", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "existing" {
		t.Fatal("existing destination changed", string(data), err)
	}
	if data, err := os.ReadFile(pending.Name()); err != nil || string(data) != "capture" {
		t.Fatal("failed commit lost the flushed capture", string(data), err)
	}
	if err := pending.Cleanup(); err != nil {
		t.Fatal(err)
	}
	assertEntries(t, dir, 1)
}
