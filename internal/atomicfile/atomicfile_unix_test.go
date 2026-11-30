//go:build unix

package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func TestDirectorySyncFailureIsReportedAfterPublication(t *testing.T) {
	for _, exclusive := range []bool{false, true} {
		dir := t.TempDir()
		temporary, target := filepath.Join(dir, "temporary"), filepath.Join(dir, "fence")
		if err := os.WriteFile(temporary, []byte("dispatch intent"), 0600); err != nil {
			t.Fatal(err)
		}
		injected := errors.New("directory fsync failed")
		err := publishUnix(temporary, target, exclusive, os.Rename, os.Link, renameNoReplace, func(path string) error {
			if path != dir {
				t.Fatal("wrong directory synced", path)
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != "dispatch intent" {
				t.Fatal("directory synced before publication", string(data), err)
			}
			return injected
		})
		if !errors.Is(err, injected) {
			t.Fatal("publication concealed durability failure", err)
		}
	}
}

func TestExclusivePublicationFallsBackToNoReplaceRename(t *testing.T) {
	unsupportedLink := func(oldpath, newpath string) error {
		return &os.LinkError{Op: "link", Old: oldpath, New: newpath, Err: syscall.EPERM}
	}
	noSync := func(string) error { return nil }
	dir := t.TempDir()
	temporary, target := filepath.Join(dir, "temporary"), filepath.Join(dir, "backup")
	write := func(name, text string) {
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(temporary, "new")
	write(target, "existing")
	if err := publishUnix(temporary, target, true, os.Rename, unsupportedLink, renameNoReplace, noSync); !errors.Is(err, os.ErrExist) {
		if errors.Is(err, syscall.EPERM) {
			t.Skip("no-replace rename is unsupported here", err)
		}
		t.Fatal("fallback replaced or hid an existing destination", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "existing" {
		t.Fatal("existing destination changed", string(data), err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := publishUnix(temporary, target, true, os.Rename, unsupportedLink, renameNoReplace, noSync); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "new" {
		t.Fatal("fallback did not publish the file", string(data), err)
	}
	if _, err := os.Stat(temporary); !os.IsNotExist(err) {
		t.Fatal("rename left the temporary name", err)
	}
	write(temporary, "new")
	unsupportedRename := func(string, string) error { return errors.ErrUnsupported }
	if err := publishUnix(temporary, filepath.Join(dir, "other"), true, os.Rename, unsupportedLink, unsupportedRename, noSync); !errors.Is(err, syscall.EPERM) {
		t.Fatal("unsupported fallback lost the link failure", err)
	}
}

func TestMkdirAllSyncsOnlyCreatedDirectories(t *testing.T) {
	root := t.TempDir()
	existing := filepath.Join(root, "existing")
	if err := os.Mkdir(existing, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(existing, "a", "b")
	var synced []string
	record := func(path string) error {
		synced = append(synced, path)
		return syncDirectory(path)
	}
	if err := mkdirAll(target, 0700, record); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("directory not created privately", info, err)
	}
	if !slices.Equal(synced, []string{existing, filepath.Join(existing, "a")}) {
		t.Fatal("synced directories other than the created entries' parents", synced)
	}
	synced = nil
	if err := mkdirAll(target, 0700, record); err != nil || len(synced) != 0 {
		t.Fatal("existing directory rejected or resynced", synced, err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MkdirAll(filepath.Join(file, "child"), 0700); !errors.Is(err, syscall.ENOTDIR) {
		t.Fatal("file ancestor accepted", err)
	}
}
