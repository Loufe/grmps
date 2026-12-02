package contract_test

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestJobDownloadContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	original := filepath.Join(t.TempDir(), "original.txt")
	if err := os.WriteFile(original, []byte("Native job artifact\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.command(t, "", "media", "upload", original)
	started := s.command(t, "", "api", "POST", "media/archive/", "--result", "record")
	id := started.Obj("task").Str("id")
	if id == "" {
		t.Fatal("native job dispatch missing ID", started)
	}
	// A lost job observed by ID is classified by this name (job.readOnlyTasks).
	if status := s.command(t, "", "server-job", "get", id); status.Str("name") != "gramps_webapi.api.tasks.export_media" {
		t.Fatal("native job name changed; update the read-only task names", status)
	}
	destination := filepath.Join(t.TempDir(), "archive.zip")
	result := s.command(t, "", "server-job", "download", id, "--output", destination, "--wait")
	if result["downloaded"] != true || result.Str("job_id") != id || result.Str("state") != "SUCCESS" {
		t.Fatal("native server-job download failed", result)
	}
	archive, err := zip.OpenReader(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(archive.Close()) }()
	if len(archive.File) != 1 {
		t.Fatal("native archive entry missing", archive.File)
	}
	entry, err := archive.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(entry.Close()) }()
	content, err := io.ReadAll(entry)
	if err != nil || string(content) != "Native job artifact\n" {
		t.Fatal("native artifact bytes changed", string(content), err)
	}
}
