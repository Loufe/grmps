package backup

import (
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func md5Text(text string) string {
	sum := md5.Sum([]byte(text))
	return hex.EncodeToString(sum[:])
}

// seedOriginal stores a synthetic media record whose checksum matches text.
func seedOriginal(t *testing.T, server *grampsfake.Server, handle, path, text string) {
	t.Helper()
	server.Seed(t, "media", resource.Object{"handle": handle, "gramps_id": "O-" + handle, "path": path, "checksum": md5Text(text), "mime": "image/jpeg"})
	server.SeedFile(t, handle, []byte(text))
}

func fileDownloads(server *grampsfake.Server) int {
	count := 0
	for _, request := range server.Requests() {
		if request.Method == "GET" && strings.HasSuffix(request.Path, "/file") {
			count++
		}
	}
	return count
}

func readMirror(t *testing.T, directory, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(directory, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMirrorMediaDownloadsOnlyMissingOrChangedOriginals(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	seedOriginal(t, server, "m1", "scans/register-1901.jpg", "register")
	seedOriginal(t, server, "m2", `scans\register-1901.jpg`, "register")
	seedOriginal(t, server, "m3", "../outside/letter.pdf", "letter")
	seedOriginal(t, server, "m4", "/srv/media/portrait.png", "portrait")
	directory := filepath.Join(t.TempDir(), "mirror")
	client := server.Client()

	result, err := MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{HandleDirectory + "/m3.pdf", HandleDirectory + "/m4.png", "scans/register-1901.jpg"}
	if result.MediaRecords != 4 || result.Files != 3 || !slices.Equal(result.Downloaded, want) || !slices.Equal(result.NamedByHandle, want[:2]) || !result.Complete || fileDownloads(server) != 3 {
		t.Fatalf("first mirror: %#v, %d downloads", result, fileDownloads(server))
	}
	for name, text := range map[string]string{want[0]: "letter", want[1]: "portrait", want[2]: "register"} {
		if got := readMirror(t, directory, name); got != text {
			t.Fatalf("%s holds %q", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(directory), "outside")); !os.IsNotExist(err) {
		t.Fatal("unsafe server path escaped the mirror", err)
	}

	result, err = MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory})
	if err != nil || result.Unchanged != 3 || len(result.Downloaded) != 0 || fileDownloads(server) != 3 {
		t.Fatalf("rerun downloaded unchanged originals: %#v, %v, %d downloads", result, err, fileDownloads(server))
	}

	seedOriginal(t, server, "m4", "/srv/media/portrait.png", "retouched portrait")
	if err := os.WriteFile(filepath.Join(directory, "scans", "register-1901.jpg"), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err = MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory})
	if err != nil || result.Unchanged != 1 || !slices.Equal(result.Downloaded, []string{want[1], want[2]}) || fileDownloads(server) != 5 {
		t.Fatalf("changed originals were not refreshed: %#v, %v", result, err)
	}
	if readMirror(t, directory, want[1]) != "retouched portrait" || readMirror(t, directory, want[2]) != "register" {
		t.Fatal("changed originals hold stale bytes")
	}
}

func TestMirrorMediaRejectsChecksumMismatchWithoutReplacingLocalFile(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	seedOriginal(t, server, "m1", "scans/census.jpg", "census")
	seedOriginal(t, server, "m2", "scans/deed.jpg", "deed")
	directory := t.TempDir()
	client := server.Client()
	if _, err := MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory}); err != nil {
		t.Fatal(err)
	}
	server.Seed(t, "media", resource.Object{"handle": "m1", "gramps_id": "O-m1", "path": "scans/census.jpg", "checksum": md5Text("corrected census"), "mime": "image/jpeg"})
	server.SeedFile(t, "m1", []byte("truncated"))

	result, err := MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory})
	if err == nil || result.Complete || len(result.Failures) != 1 || result.Failures[0].Handle != "m1" || !strings.Contains(result.Failures[0].Error, "checksum") || result.Unchanged != 1 {
		t.Fatalf("checksum mismatch accepted: %#v, %v", result, err)
	}
	if readMirror(t, directory, "scans/census.jpg") != "census" {
		t.Fatal("unverified bytes replaced the local original")
	}
	entries, err := os.ReadDir(filepath.Join(directory, "scans"))
	if err != nil || len(entries) != 2 {
		t.Fatal("partial download left behind", entries, err)
	}
}

func TestMirrorMediaPrunesOnlyAfterAllOriginalsSucceed(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	seedOriginal(t, server, "m1", "scans/old.jpg", "last good backup")
	directory := t.TempDir()
	client := server.Client()
	if _, err := MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory}); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(directory, "stale.jpg")
	if err := os.WriteFile(stale, []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	server.Seed(t, "media", resource.Object{"handle": "m1", "gramps_id": "O-m1", "path": "scans/new.jpg", "checksum": md5Text("new scan"), "mime": "image/jpeg"})
	server.SeedFile(t, "m1", []byte("broken download"))
	seedOriginal(t, server, "m2", "scans/other.jpg", "other scan")

	result, err := MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory, Prune: true})
	if err == nil || result.Complete || len(result.Failures) != 1 || result.Failures[0].Handle != "m1" || len(result.Pruned) != 0 || !slices.Equal(result.Downloaded, []string{"scans/other.jpg"}) {
		t.Fatalf("incomplete mirror pruned or skipped an independent original: %#v, %v", result, err)
	}
	if readMirror(t, directory, "scans/old.jpg") != "last good backup" || readMirror(t, directory, "stale.jpg") != "stale" || readMirror(t, directory, "scans/other.jpg") != "other scan" {
		t.Fatal("incomplete mirror lost local originals")
	}
	if _, err := os.Stat(filepath.Join(directory, "scans", "new.jpg")); !os.IsNotExist(err) {
		t.Fatal("unverified replacement was published", err)
	}

	server.SeedFile(t, "m1", []byte("new scan"))
	result, err = MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory, Prune: true})
	if err != nil || !result.Complete || len(result.Failures) != 0 || !slices.Equal(result.Pruned, []string{"scans/old.jpg", "stale.jpg"}) || !slices.Equal(result.Downloaded, []string{"scans/new.jpg"}) || result.Unchanged != 1 {
		t.Fatalf("successful retry did not finish the mirror and prune: %#v, %v", result, err)
	}
	if readMirror(t, directory, "scans/new.jpg") != "new scan" {
		t.Fatal("successful retry did not publish the replacement")
	}
}

func TestMirrorMediaPrunesOnlyWhenRequested(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	seedOriginal(t, server, "m1", "scans/kept.jpg", "kept")
	directory := t.TempDir()
	stale := []string{"old/removed.jpg", HandleDirectory + "/gone.png", ".grmps-interrupted"}
	for _, name := range stale {
		file := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("stale"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	client := server.Client()
	result, err := MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory})
	if err != nil || len(result.Pruned) != 0 {
		t.Fatalf("mirror pruned without --prune: %#v, %v", result, err)
	}
	for _, name := range stale {
		readMirror(t, directory, name)
	}
	result, err = MirrorMedia(t.Context(), client, MirrorOptions{Directory: directory, Prune: true})
	slices.Sort(stale)
	if err != nil || !slices.Equal(result.Pruned, stale) || result.Unchanged != 1 {
		t.Fatalf("incorrect prune: %#v, %v", result, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != "scans" || readMirror(t, directory, "scans/kept.jpg") != "kept" {
		t.Fatal("prune removed a kept original or left an empty directory", entries, err)
	}
}

func TestMirrorMediaKeepsWritesInsideDirectory(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	seedOriginal(t, server, "m1", "linked/escape.jpg", "escape")
	seedOriginal(t, server, "m2", "scans/safe.jpg", "safe")
	base := t.TempDir()
	directory, outside := filepath.Join(base, "mirror"), filepath.Join(base, "outside")
	for _, dir := range []string{directory, outside} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(directory, "linked")); err != nil {
		t.Skip("symlinks are unavailable", err)
	}
	result, err := MirrorMedia(t.Context(), server.Client(), MirrorOptions{Directory: directory})
	if err == nil || len(result.Failures) != 1 || result.Failures[0].File != "linked/escape.jpg" || !slices.Equal(result.Downloaded, []string{"scans/safe.jpg"}) {
		t.Fatalf("escaping symlink accepted: %#v, %v", result, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("mirror wrote outside its directory", entries, err)
	}
}

func TestMirrorLayoutKeepsSafeDistinctPaths(t *testing.T) {
	t.Parallel()
	record := func(handle, path, checksum string) resource.Object {
		return resource.Object{"handle": handle, "gramps_id": "O-" + handle, "path": path, "checksum": checksum}
	}
	files := mirrorLayout([]resource.Object{
		record("h01", "scans/Photo.jpg", "a"),
		record("h02", "scans/photo.jpg", "b"),
		record("h03", "letters", "c"),
		record("h04", "letters/one.pdf", "d"),
		record("h05", "shared.jpg", "e"),
		record("h06", "./shared.jpg", "e"),
		record("h07", "conflict.jpg", "f"),
		record("h08", "conflict.jpg", "g"),
		record("h09", "_BY-HANDLE/x.jpg", "h"),
		record("h10", "C:/tree/media/y.tif", "i"),
		record("h11", "", ""),
		record("bad/handle", "../z.jpeg", "j"),
		record("h12", "Cafe\u0301.jpg", "k"),
		record("h13", "Caf\u00e9.jpg", "l"),
	})
	got := map[string]string{}
	problems := map[string]string{}
	for _, file := range files {
		got[file.Handle] = file.Name
		problems[file.Handle] = file.Problem
	}
	want := map[string]string{
		"h01": "_by-handle/h01.jpg", "h02": "_by-handle/h02.jpg",
		"h03": "_by-handle/h03", "h04": "letters/one.pdf",
		"h05": "shared.jpg",
		"h07": "_by-handle/h07.jpg", "h08": "_by-handle/h08.jpg",
		"h09": "_by-handle/h09.jpg", "h10": "_by-handle/h10.tif", "h11": "_by-handle/h11",
		"bad/handle": "_by-handle/bad/handle.jpeg",
		"h12":        "_by-handle/h12.jpg", "h13": "_by-handle/h13.jpg",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d files, want %d: %#v", len(got), len(want), got)
	}
	for handle, name := range want {
		if got[handle] != name {
			t.Errorf("%s: got %q, want %q", handle, got[handle], name)
		}
	}
	if problems["h11"] == "" || problems["bad/handle"] == "" || problems["h05"] != "" || problems["h01"] != "" {
		t.Fatalf("incorrect layout problems: %#v", problems)
	}
	if !slices.IsSortedFunc(files, func(a, b mirrorFile) int { return strings.Compare(a.Name, b.Name) }) {
		t.Fatal("layout is not sorted by local name")
	}
}

func TestMirrorMediaDoesNotShareUnverifiedOriginals(t *testing.T) {
	t.Parallel()
	server := grampsfake.New(t)
	for handle, name := range map[string]string{"m1": "scans/photo.jpg", "m2": `scans\photo.jpg`, "m3": "solo.jpg"} {
		server.Seed(t, "media", resource.Object{"handle": handle, "gramps_id": "O-" + handle, "path": name, "mime": "image/jpeg"})
		server.SeedFile(t, handle, []byte(handle))
	}
	directory := t.TempDir()
	result, err := MirrorMedia(t.Context(), server.Client(), MirrorOptions{Directory: directory})
	want := []string{HandleDirectory + "/m1.jpg", HandleDirectory + "/m2.jpg", "solo.jpg"}
	if err != nil || !result.Complete || !slices.Equal(result.Unverified, want) {
		t.Fatalf("expected three unverified originals, got %#v, %v", result, err)
	}
	for i, handle := range []string{"m1", "m2", "m3"} {
		if got := readMirror(t, directory, want[i]); got != handle {
			t.Errorf("%s holds %q, want %q", want[i], got, handle)
		}
	}
}

func TestMirrorMediaPrunesDistinctSpellingsOnly(t *testing.T) {
	t.Parallel()
	for _, old := range []string{"Café.jpg", "cafe\u0301.jpg"} {
		t.Run(old, func(t *testing.T) {
			server := grampsfake.New(t)
			directory := t.TempDir()
			if err := os.WriteFile(filepath.Join(directory, old), []byte("portrait"), 0600); err != nil {
				t.Fatal(err)
			}
			const current = "café.jpg"
			seedOriginal(t, server, "m1", current, "portrait")
			result, err := MirrorMedia(t.Context(), server.Client(), MirrorOptions{Directory: directory, Prune: true})
			if err != nil || !result.Complete || readMirror(t, directory, current) != "portrait" {
				t.Fatalf("lost the current original: %#v, %v", result, err)
			}
			entries, err := os.ReadDir(directory)
			if err != nil || len(entries) != 1 {
				t.Fatalf("expected one local file after pruning, got %v, %v", entries, err)
			}
		})
	}
}
