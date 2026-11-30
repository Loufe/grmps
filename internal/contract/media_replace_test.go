package contract_test

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestMediaReplacementContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Media owner")
	source := s.written(t, "", "sources", "create", "--title", "Archive")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "14")
	dir := t.TempDir()
	oldFile, newFile, backup := filepath.Join(dir, "old.txt"), filepath.Join(dir, "new.txt"), filepath.Join(dir, "backup.txt")
	oldBytes, newBytes := []byte("Old transcript\n"), []byte("Updated transcript\n")
	if err := os.WriteFile(oldFile, oldBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, newBytes, 0600); err != nil {
		t.Fatal(err)
	}
	media := s.written(t, "", "media", "upload", oldFile, "--title", "Retained caption", "--citation", citation.Str("handle"), "--to", "person:"+person.Str("handle"))
	handle := media.Str("handle")
	before := s.stored(t, resource.Media, handle)
	ownerBefore := s.stored(t, resource.People, person.Str("handle"))
	result := s.confirmed(t, "", "media", "replace", handle, newFile, "--overwrite", "--backup", backup)
	after := s.stored(t, resource.Media, handle)
	if result["verified"] != true || result.Obj("result").Obj("file_verification")["verified"] != true || result.Str("outcome") != "updated" {
		t.Fatal("native replacement unverified", result)
	}
	for _, record := range []resource.Object{before, after} {
		for _, field := range []string{"path", "checksum", "mime", "change"} {
			delete(record, field)
		}
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(ownerBefore, s.stored(t, resource.People, person.Str("handle"))) {
		t.Fatal("replacement changed evidence or owner references", before, after)
	}
	saved, _ := os.ReadFile(backup)
	metadata, _ := os.ReadFile(backup + ".json")
	if !bytes.Equal(saved, oldBytes) || !bytes.Contains(metadata, []byte("Retained caption")) {
		t.Fatal("previous original or metadata not saved")
	}
	if repeat := s.confirmed(t, "", "media", "replace", handle, newFile, "--overwrite"); repeat.Str("outcome") != "unchanged" {
		t.Fatal("repeated replacement not a no-op", repeat)
	}
	current := s.stored(t, resource.Media, handle)
	missing, _ := resource.Clone(current)
	missing["path"] = "missing-original.txt"
	if _, err := testWriteRuntime(t, s.writer).Execute(t.Context(), []write.Step{{Type: resource.Media, Before: current, After: missing}}); err != nil {
		t.Fatal(err)
	}
	restored := s.command(t, "", "media", "replace", handle, newFile, "--missing")
	if restored["verified"] != true || s.stored(t, resource.Media, handle).Str("path") != "missing-original.txt" {
		t.Fatal("missing-original restoration changed native path", restored)
	}
	checkStaleReplacementRefused(t, s, handle, oldBytes)
}

// checkStaleReplacementRefused proves the server refuses a file PUT whose
// If-Match names a superseded checksum, the guard media replace relies on
// after its under-lock read (gramps-web-api v3.26.1 api/resources/file.py:115-118).
func checkStaleReplacementRefused(t *testing.T, s session, handle string, supersededBytes []byte) {
	t.Helper()
	current := s.stored(t, resource.Media, handle)
	superseded := md5.Sum(supersededBytes)
	if current.Str("checksum") == hex.EncodeToString(superseded[:]) {
		t.Fatal("superseded checksum is still current", current)
	}
	var refused *gramps.APIError
	_, err := s.writer.Do(t.Context(), gramps.Request{Method: "PUT", Path: "media/" + url.PathEscape(handle) + "/file", Body: []byte("Concurrent transcript\n"), ContentType: "text/plain", IfMatch: strconv.Quote(hex.EncodeToString(superseded[:]))})
	if !errors.As(err, &refused) || refused.StatusCode != http.StatusPreconditionFailed {
		t.Fatal("stale If-Match replacement was not refused with 412", err)
	}
	if !reflect.DeepEqual(current, s.stored(t, resource.Media, handle)) {
		t.Fatal("refused replacement changed the media record")
	}
}
