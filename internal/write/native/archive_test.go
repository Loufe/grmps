package native

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNativeArchiveRejectsAmbiguousPathsDuplicatesAndBadCRC(t *testing.T) {
	for _, names := range [][]string{{".."}, {"../outside"}, {"/absolute"}, {"a/../b"}, {"a\\b"}, {"C:file"}, {"same", "same"}, {"bad-crc"}} {
		t.Run(names[0], func(t *testing.T) {
			var archive bytes.Buffer
			z := zip.NewWriter(&archive)
			for _, name := range names {
				w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
				if err != nil {
					t.Fatal(err)
				}
				testcheck.Check(t).Result(w.Write([]byte("Archive integrity fixture")))
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			body := archive.Bytes()
			if names[0] == "bad-crc" {
				index := bytes.Index(body, []byte("Archive integrity fixture"))
				body[index] ^= 1
			}
			file := filepath.Join(t.TempDir(), "archive.zip")
			if err := os.WriteFile(file, body, 0600); err != nil {
				t.Fatal(err)
			}
			snapshot, err := stagedfile.SnapshotFile(t.Context(), file, fileinput.FileDigest{}, "")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { testcheck.Check(t).Error(snapshot.Close()) }()
			if _, err := inspectNativeArchive(t.Context(), snapshot); err == nil {
				t.Fatal("invalid ZIP accepted")
			}
		})
	}
}
