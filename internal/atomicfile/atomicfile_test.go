package atomicfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestPrivatePublicationAndExclusiveCreation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "state")
	if err := MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	if err := Create(path, Bytes([]byte("first"))); err != nil {
		t.Fatal(err)
	}
	if err := Create(path, Bytes([]byte("overwrite"))); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive creation: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "first" {
		t.Fatal(string(data), err)
	}
	if err := Replace(path, Bytes([]byte("replacement"))); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("private permissions", info, err)
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing deletion", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal("temporary state leaked", entries, err)
	}
}

func TestClaimKeepsExistingFilesAndRemovesFailedOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output")
	if err := Claim(path, func(w io.Writer) error { _, err := io.WriteString(w, "first"); return err }); err != nil {
		t.Fatal(err)
	}
	if err := Claim(path, func(io.Writer) error { t.Fatal("filled an existing file"); return nil }); !errors.Is(err, os.ErrExist) {
		t.Fatal("existing output", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "first" {
		t.Fatal(string(data), err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("private permissions", info, err)
	}
	failed := filepath.Join(dir, "failed")
	injected := errors.New("transfer failed")
	if err := Claim(failed, func(w io.Writer) error {
		if _, err := io.WriteString(w, "partial"); err != nil {
			return err
		}
		return injected
	}); !errors.Is(err, injected) {
		t.Fatal(err)
	}
	if _, err := os.Stat(failed); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed output remained", err)
	}
}

func TestExclusiveCreationHasOneConcurrentWinner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "receipt")
	var workers sync.WaitGroup
	results := make(chan error, 8)
	for range 8 {
		workers.Go(func() { results <- Create(path, Bytes([]byte("complete receipt"))) })
	}
	workers.Wait()
	close(results)
	winners := 0
	for err := range results {
		if err == nil {
			winners++
		} else if !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatal("exclusive receipt winners", winners)
	}
}

func TestOpenReaderAllowsStateReplacementAndRemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := Replace(path, Bytes([]byte("old state"))); err != nil {
		t.Fatal(err)
	}
	reader, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(reader.Close()) }()
	if err := Replace(path, Bytes([]byte("new state"))); err != nil {
		t.Fatal("reader blocked replacement", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "new state" {
		t.Fatal("new reader did not see replacement", string(data), err)
	}
	if data, err := io.ReadAll(reader); err != nil || string(data) != "old state" {
		t.Fatal("replacement changed the open reader", string(data), err)
	}
	replacement, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(replacement.Close()) }()
	if err := Remove(path); err != nil {
		t.Fatal("reader blocked removal", err)
	}
	if _, err := os.ReadFile(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("removed state is still visible", err)
	}
	if data, err := io.ReadAll(replacement); err != nil || string(data) != "new state" {
		t.Fatal("removal changed the open reader", string(data), err)
	}
}

type failingFile struct {
	privateFile
	events *[]string
	fail   string
	err    error
}

func (f *failingFile) Write(data []byte) (int, error) {
	*f.events = append(*f.events, "write")
	if f.fail == "write" {
		return 0, f.err
	}
	if f.fail == "short" {
		return len(data) - 1, nil
	}
	return f.privateFile.Write(data)
}
func (f *failingFile) Sync() error {
	*f.events = append(*f.events, "sync")
	if f.fail == "sync" {
		return f.err
	}
	return f.privateFile.Sync()
}
func (f *failingFile) Close() error {
	*f.events = append(*f.events, "close")
	err := f.privateFile.Close()
	if f.fail == "close" {
		return errors.Join(f.err, err)
	}
	return err
}

func TestFailedPreparationNeverPublishesState(t *testing.T) {
	for _, exclusive := range []bool{false, true} {
		for _, failure := range []string{"", "write", "short", "sync", "close", "publish"} {
			t.Run(fmt.Sprintf("exclusive=%v/%s", exclusive, failure), func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, "fence")
				expected := "old state"
				if exclusive {
					expected = ""
				} else if err := Replace(path, Bytes([]byte(expected))); err != nil {
					t.Fatal(err)
				}
				var events []string
				err := create(path, Bytes([]byte("new intent")), exclusive, failingOperations(filesystem(), &events, failure))
				if checkInjected(t, failure, events, err) {
					expected = "new intent"
				}
				assertState(t, path, expected)
				files := 1
				if expected == "" {
					files = 0
				}
				if entries, err := os.ReadDir(dir); err != nil || len(entries) != files {
					t.Fatal("temporary state leaked", entries, err)
				}
			})
		}
	}
}

var errInjected = errors.New("injected failure")

// failingOperations records base's file operations and injects failure into
// one.
func failingOperations(base operations, events *[]string, failure string) operations {
	ops := base
	ops.temporary = func(dir string) (privateFile, error) {
		file, err := base.temporary(dir)
		if err != nil {
			return nil, err
		}
		return &failingFile{privateFile: file, events: events, fail: failure, err: errInjected}, nil
	}
	ops.publish = func(temporary, path string, exclusive bool) error {
		*events = append(*events, "publish")
		if failure == "publish" {
			return errInjected
		}
		return base.publish(temporary, path, exclusive)
	}
	return ops
}

// checkInjected checks that an operation failed with the injected failure, or
// published in order without one, and reports whether it published.
func checkInjected(t *testing.T, failure string, events []string, err error) bool {
	t.Helper()
	switch {
	case failure == "":
		if err != nil || !slices.Equal(events, []string{"write", "sync", "close", "publish"}) {
			t.Fatal(events, err)
		}
		return true
	case failure == "short":
		if !errors.Is(err, io.ErrShortWrite) {
			t.Fatal(err)
		}
	case !errors.Is(err, errInjected):
		t.Fatal(err)
	}
	if failure != "publish" && slices.Contains(events, "publish") {
		t.Fatal("published before preparation succeeded", events)
	}
	return false
}

// assertState checks path's content; empty content means no file.
func assertState(t *testing.T, path, content string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if content == "" && !errors.Is(err, os.ErrNotExist) || content != "" && (err != nil || string(data) != content) {
		t.Fatal("unexpected state", string(data), err)
	}
}

func TestCreateRefusesToReplaceAndNeverShowsPartialOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	fill := func(text string, failure error) func(io.Writer) error {
		return func(w io.Writer) error {
			if _, err := io.WriteString(w, text); err != nil {
				return err
			}
			if data, err := os.ReadFile(path); err == nil && string(data) == text {
				t.Fatal("destination visible while being filled")
			}
			return failure
		}
	}
	if err := Create(path, fill("partial", errInjected)); !errors.Is(err, errInjected) {
		t.Fatal("fill failure was hidden", err)
	}
	assertState(t, path, "")
	if err := Create(path, fill("first", nil)); err != nil {
		t.Fatal(err)
	}
	if err := Create(path, fill("second", nil)); !errors.Is(err, os.ErrExist) {
		t.Fatal("replaced or hid an existing destination", err)
	}
	assertState(t, path, "first")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("temporary state leaked", entries, err)
	}
}

func TestJSONKeepsMarshalEncoding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fence.json")
	value := map[string]any{"note": "<a & b>", "count": 2}
	if err := Replace(path, JSON(value)); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	assertState(t, path, string(want)+"\n")
	if err := Replace(path, JSON(func() {})); err == nil {
		t.Fatal("unencodable value accepted")
	}
	assertState(t, path, string(want)+"\n")
}

func TestCreateUniqueNumbersCollisionsWithoutReplacing(t *testing.T) {
	dir := t.TempDir()
	name := func(attempt int) string { return []string{"capture", "capture-2", "capture-3"}[attempt] }
	if err := os.WriteFile(filepath.Join(dir, "capture"), []byte("earlier"), 0600); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, content := range []string{"second", "third"} {
		path, err := CreateUnique(dir, name, func(w io.Writer) error { _, err := io.WriteString(w, content); return err }, func(partial string) error {
			if data, err := os.ReadFile(partial); err != nil || string(data) != content {
				t.Fatal("check did not see the complete flushed file", string(data), err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	if !slices.Equal(paths, []string{filepath.Join(dir, "capture-2"), filepath.Join(dir, "capture-3")}) {
		t.Fatal("wrong unique names", paths)
	}
	for name, content := range map[string]string{"capture": "earlier", "capture-2": "second", "capture-3": "third"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != content {
			t.Fatal(name, string(data), err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 3 {
		t.Fatal("partial file leaked", entries, err)
	}
}

func TestCreateUniqueNeverPublishesInterruptedOrRejectedFiles(t *testing.T) {
	injected := errors.New("injected failure")
	for _, failure := range []string{"fill", "check"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			published := false
			ops := filesystem()
			ops.publish = func(string, string, bool) error { published = true; return nil }
			path, err := createUnique(dir, func(int) string { return "capture" }, func(w io.Writer) error {
				if _, err := io.WriteString(w, "truncated"); err != nil || failure == "fill" {
					return errors.Join(err, injected)
				}
				return nil
			}, func(string) error {
				if failure == "check" {
					return injected
				}
				return nil
			}, ops)
			if !errors.Is(err, injected) || path != "" || published {
				t.Fatal("published an incomplete file", path, published, err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatal("partial file leaked", entries, err)
			}
		})
	}
}

func TestCreateUniqueGivesConcurrentWritersDistinctNames(t *testing.T) {
	dir := t.TempDir()
	name := func(attempt int) string { return "capture-" + string(rune('a'+attempt)) }
	var workers sync.WaitGroup
	results := make(chan string, 8)
	for range 8 {
		workers.Go(func() {
			path, err := CreateUnique(dir, name, func(w io.Writer) error { _, err := io.WriteString(w, "complete"); return err }, func(string) error { return nil })
			if err != nil {
				t.Error(err)
			}
			results <- path
		})
	}
	workers.Wait()
	close(results)
	seen := map[string]bool{}
	for path := range results {
		seen[path] = true
	}
	if entries, err := os.ReadDir(dir); err != nil || len(seen) != 8 || len(entries) != 8 {
		t.Fatal("concurrent captures shared or leaked names", seen, entries, err)
	}
}

func TestReplaceInRootCreatesDirectoriesAndKeepsOldBytesOnFailure(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(root.Close()) }()
	name := filepath.Join("scans", "1901", "page.jpg")
	write := func(text string, failure error) error {
		return ReplaceInRoot(root, name, func(w io.Writer) error {
			if _, err := io.WriteString(w, text); err != nil {
				return err
			}
			return failure
		})
	}
	for _, text := range []string{"first", "second"} {
		if err := write(text, nil); err != nil {
			t.Fatal(err)
		}
	}
	injected := errors.New("checksum mismatch")
	if err := write("partial", injected); !errors.Is(err, injected) {
		t.Fatal("fill failure was hidden", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != "second" {
		t.Fatal("failed fill replaced the destination", string(data), err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "scans", "1901")); err != nil || len(entries) != 1 {
		t.Fatal("partial file left behind", entries, err)
	}
	if err := RemoveInRoot(root, name); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceInRoot(root, filepath.Join("..", "escape"), func(io.Writer) error { return nil }); err == nil {
		t.Fatal("write escaped the root")
	}
}

func TestFailedRootPreparationKeepsOldBytes(t *testing.T) {
	for _, failure := range []string{"", "write", "short", "sync", "close", "publish"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { testcheck.Check(t).Error(root.Close()) }()
			name := filepath.Join("scans", "page.jpg")
			if err := ReplaceInRoot(root, name, Bytes([]byte("old scan"))); err != nil {
				t.Fatal(err)
			}
			var events []string
			err = create(name, Bytes([]byte("new scan")), false, failingOperations(rootOperations(root), &events, failure))
			expected := "old scan"
			if checkInjected(t, failure, events, err) {
				expected = "new scan"
			}
			assertState(t, filepath.Join(dir, name), expected)
			if entries, err := os.ReadDir(filepath.Join(dir, "scans")); err != nil || len(entries) != 1 {
				t.Fatal("temporary state leaked", entries, err)
			}
		})
	}
}

func TestRootPublicationRefusesNoReplace(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(root.Close()) }()
	if err := create("page.jpg", Bytes([]byte("scan")), true, rootOperations(root)); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal("root publication claimed no-replace semantics", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("temporary state leaked", entries, err)
	}
}
