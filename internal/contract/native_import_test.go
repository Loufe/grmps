package contract_test

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestNativeRestoreContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	tree := s.command(t, "", "tree", "get", "-").Str("id")
	person := s.written(t, "", "people", "create", "--given", "Original", "--set", "private=true")
	dir := t.TempDir()
	backup, receipt := filepath.Join(dir, "tree.gramps"), filepath.Join(dir, "restore.json")
	s.command(t, "", "export", "generate", "gramps", "--exclude-private=false", "--output", backup)
	s.command(t, "", "people", "edit", person.Str("handle"), "--given", "Changed")
	extra := s.written(t, "", "people", "create", "--given", "Added after backup")
	preview := s.command(t, "", "tree", "restore", backup, "--target-tree", tree, "--dry-run")
	if preview.Obj("changes").Obj("to_update").Str("people") != "1" || preview.Obj("changes").Obj("to_delete").Str("people") != "1" {
		t.Fatal("incorrect native changeset", preview)
	}
	result := s.command(t, "", "tree", "restore", backup, "--target-tree", tree, "--expect", preview.Str("review_hash"), "--receipt", receipt)
	if result["verified"] != true || result.Obj("result").Obj("verification")["records_match_backup"] != true || s.stored(t, resource.People, person.Str("handle")).Obj("primary_name").Str("first_name") != "Original" {
		t.Fatal("restore not verified", result)
	}
	if found, err := resource.Stored(t.Context(), s.client, resource.People, extra.Str("handle")); err == nil || found != nil {
		t.Fatal("extra record survived restore", found, err)
	}
	preview = s.command(t, "", "tree", "restore", backup, "--target-tree", tree, "--dry-run")
	noop := s.command(t, "", "tree", "restore", backup, "--target-tree", tree, "--expect", preview.Str("review_hash"), "--receipt", filepath.Join(dir, "noop.json"))
	if noop.Str("outcome") != "unchanged" || noop.Obj("result")["no_dispatch"] != true {
		t.Fatal("equal restore dispatched", noop)
	}
	moved := filepath.Join(dir, "moved.gramps")
	if err := os.Rename(backup, moved); err != nil {
		t.Fatal(err)
	}
	recovered := s.command(t, "", "receipt", "verify", receipt, "--file", moved)
	if recovered["verified"] != true {
		t.Fatal("completed receipt verification failed", recovered)
	}
}

func TestNativeAdditiveImportContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	tree := s.command(t, "", "tree", "get", "-").Str("id")
	person := s.written(t, "", "people", "create", "--given", "Original", "--set", "private=true")
	before := s.stored(t, resource.People, person.Str("handle"))
	dir := t.TempDir()
	export := filepath.Join(dir, "tree.gramps")
	s.command(t, "", "export", "generate", "gramps", "--exclude-private=false", "--output", export)
	if inspected := s.command(t, "", "collection", "inspect", export); inspected.Obj("counts").Str("person") != "1" || inspected.Obj("origin").Str("format") != "gramps" {
		t.Fatal("native Gramps XML export not read as a collection", inspected)
	}
	preview := s.command(t, "", "import", "file", export, "--extension", "gramps", "--target-tree", tree, "--dry-run")
	if preview.Obj("changes").Str("people") != "1" {
		t.Fatal("import counts not reviewed", preview)
	}
	result := s.command(t, "", "import", "file", export, "--extension", "gramps", "--target-tree", tree, "--expect", preview.Str("review_hash"), "--receipt", filepath.Join(dir, "import.json"))
	verification := result.Obj("result").Obj("verification")
	if result["verified"] != true || verification["existing_unchanged"] != true || verification["counts_match"] != true || verification.Obj("added").Str("people") != "1" {
		t.Fatal("additive import unverified", result)
	}
	if !reflect.DeepEqual(before, s.stored(t, resource.People, person.Str("handle"))) {
		t.Fatal("additive import changed an existing record")
	}
}

func TestNativeMediaArchiveContract(t *testing.T) {
	requireContract(t)
	server := startContainer(t, 4, false)
	s := server.session
	tree := s.command(t, "", "tree", "get", "-").Str("id")
	dir := t.TempDir()
	file := filepath.Join(dir, "old.txt")
	if err := os.WriteFile(file, []byte("Old original"), 0600); err != nil {
		t.Fatal(err)
	}
	// The third record has a Windows path naming its member with backslashes,
	// which releases of the pinned minor restore either as a file-name match
	// storing the member's name or keeping the path, so the preview shows both.
	content := [][]byte{[]byte("New checksum original"), []byte("New path original"), []byte("Moved path original")}
	paths := []string{"missing-checksum.txt", "nested/missing-path.txt", `nested\Moved-Path.TXT`}
	members := []string{"any-name.txt", paths[1], "nested/Moved-Path.TXT"}
	media := []resource.Object{}
	for i := range content {
		created := s.written(t, "", "media", "upload", file, "--title", fmt.Sprintf("Evidence %d", i))
		before := s.stored(t, resource.Media, created.Str("handle"))
		after, _ := resource.Clone(before)
		after["path"], after["checksum"] = paths[i], ""
		after["private"] = true
		if i == 0 {
			after["checksum"] = fmt.Sprintf("%x", md5.Sum(content[i]))
		}
		if _, err := testWriteRuntime(t, s.writer).Execute(t.Context(), []write.Step{{Type: resource.Media, Before: before, After: after}}); err != nil {
			t.Fatal(err)
		}
		media = append(media, s.stored(t, resource.Media, created.Str("handle")))
	}
	archive, receipt := filepath.Join(dir, "media.zip"), filepath.Join(dir, "archive.json")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for i, name := range members {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	checkNativeArchiveVisibilityGap(t, server)
	preview := s.command(t, "", "media", "import-archive", archive, "--target-tree", tree, "--dry-run")
	if changes := preview.Obj("changes"); changes.Str("restorable_records") != "3" || !slices.ContainsFunc(resource.List(changes["targets"]), func(target resource.Object) bool {
		return target.Str("handle") == media[2].Str("handle") && target.Str("path_after") == members[2] && target["path_may_stay"] == true
	}) {
		t.Fatal("preview must include all missing targets and the Windows path change", preview)
	}
	result := s.command(t, "", "media", "import-archive", archive, "--target-tree", tree, "--expect", preview.Str("review_hash"), "--receipt", receipt)
	if result["verified"] != true || result.Obj("result").Obj("verification").Str("verified_records") != "3" {
		t.Fatal("archive unverified", result)
	}
	for i, original := range media {
		after, path := s.stored(t, resource.Media, original.Str("handle")), original.Str("path")
		if i == 2 && after.Str("path") != path {
			path = members[i]
		}
		if after.Str("path") != path || after.Str("desc") != original.Str("desc") || after.Str("checksum") != fmt.Sprintf("%x", md5.Sum(content[i])) {
			t.Fatal("archive changed native evidence", original, after)
		}
		response, err := s.client.Get(t.Context(), "media/"+original.Str("handle")+"/file", nil)
		if err != nil || !bytes.Equal(response.Body, content[i]) {
			t.Fatal("original bytes differ", err)
		}
	}
	preview = s.command(t, "", "media", "import-archive", archive, "--target-tree", tree, "--dry-run")
	noop := s.command(t, "", "media", "import-archive", archive, "--target-tree", tree, "--expect", preview.Str("review_hash"), "--receipt", filepath.Join(dir, "noop.json"))
	if noop.Str("outcome") != "unchanged" {
		t.Fatal("complete archive dispatched again", noop)
	}
	if s.command(t, "", "receipt", "verify", receipt)["verified"] != true {
		t.Fatal("archive receipt recheck failed")
	}
}
