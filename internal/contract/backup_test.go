package contract_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestBackupContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	original := filepath.Join(t.TempDir(), "original.txt")
	if err := os.WriteFile(original, []byte("Native backup original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first := s.written(t, "", "media", "upload", original)
	if err := os.WriteFile(original, []byte("Different original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	second := s.written(t, "", "media", "upload", original)
	before := s.stored(t, resource.Media, second.Str("handle"))
	after, err := resource.Clone(before)
	if err != nil {
		t.Fatal(err)
	}
	after["path"] = s.stored(t, resource.Media, first.Str("handle")).Str("path")
	step := write.Step{Type: resource.Media, Before: before, After: after}
	if _, err := testWriteRuntime(t, s.writer).Execute(t.Context(), []write.Step{step}); err != nil {
		t.Fatal(err)
	}
	backup := s.command(t, "", "backup", filepath.Join(t.TempDir(), "backup"))
	audit, boundary := backup.Obj("media_audit"), backup.Obj("transaction_check")
	if backup["complete"] != true || backup.Str("media_records") != "2" || audit.Str("unique_paths") != "1" || audit.Str("shared_references") != "1" || boundary["unchanged"] != true {
		t.Fatal("native backup failed saved-path or transaction verification", backup)
	}
}
