package cli

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestMediaReplacementAuthorizesOverwriteAndKeepsRecoveryBackup(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	oldBytes := []byte("Old transcript")
	sum := md5.Sum(oldBytes)
	record := resource.Object{"handle": "abc", "gramps_id": "O1", "path": "old.txt", "mime": "text/plain", "checksum": hex.EncodeToString(sum[:]), "desc": "Retained caption"}
	requests, puts := 0, 0
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.Method + " " + r.URL.Path {
		case "GET /api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"owner","tree":"tree"}`))
		case "GET /api/media/abc":
			body, _ := resource.Encode(record)
			testcheck.Check(t).Result(w.Write(body))
		case "GET /api/media/abc/file":
			testcheck.Check(t).Result(w.Write(oldBytes))
		case "PUT /api/media/abc/file":
			puts++
			w.WriteHeader(412)
			testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"changed checksum"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	file, backup := filepath.Join(dir, "new.txt"), filepath.Join(dir, "backup.txt")
	if err := os.WriteFile(file, []byte("New transcript"), 0600); err != nil {
		t.Fatal(err)
	}
	base := []string{"--url", server.URL, "--config", filepath.Join(dir, "absent.json"), "media", "replace", "handle:abc", file}
	if _, _, err := execute(t, "", base...); err == nil || requests != 0 {
		t.Fatal("replacement sent without authorization", err, requests)
	}
	if _, _, err := execute(t, "", append(append([]string{}, base...), "--overwrite")...); ExitCode(err) != ExitUsage || requests != 0 || !strings.Contains(err.Error(), "--overwrite requires --expect") {
		t.Fatal("overwrite sent without a reviewed hash", err, requests)
	}
	out, _, err := execute(t, "", append(append([]string{}, base...), "--overwrite", "--dry-run", "--backup", backup)...)
	var preview resource.Object
	if err != nil || puts != 0 || jsoninput.Decode([]byte(out), &preview) != nil || len(preview.Str("review_hash")) != 64 {
		t.Fatal("replacement preview wrote or lacked its review hash", out, err, puts)
	}
	if _, err := os.Stat(backup + ".json"); !os.IsNotExist(err) {
		t.Fatal("preview created metadata backup", err)
	}
	expect := []string{"--expect", preview.Str("review_hash")}
	out, _, err = execute(t, "", append(append(append([]string{}, base...), expect...), "--overwrite", "--backup", backup, "--error-format", "json")...)
	var result resource.Object
	if err == nil || jsoninput.Decode([]byte(out), &result) != nil || result.Str("outcome") != "unchanged" || puts != 1 {
		t.Fatal("rejected replacement receipt incorrect", out, err, puts)
	}
	saved, _ := os.ReadFile(backup)
	metadata, _ := os.ReadFile(backup + ".json")
	if !bytes.Equal(saved, oldBytes) || !bytes.Contains(metadata, []byte("Retained caption")) {
		t.Fatal("recovery artifacts lost")
	}
	if _, _, err := execute(t, "", append(append(append([]string{}, base...), expect...), "--overwrite", "--backup", backup)...); err == nil || puts != 1 {
		t.Fatal("existing recovery backup overwritten or replacement sent", err, puts)
	}
	textBackup := backup + ".retry"
	out, _, err = execute(t, "", append(append(append([]string{}, base...), expect...), "--overwrite", "--backup", textBackup, "--format", "text")...)
	if err == nil || !strings.Contains(out, "Previous media: O1 Retained caption") || !strings.Contains(out, textBackup+".json") || puts != 2 {
		t.Fatal("replacement failure lost recovery details in text", out, err, puts)
	}
}
