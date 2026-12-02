package backup

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

const validTreeXML = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE database PUBLIC "-//GRAMPS//DTD GRAMPS XML V1.7.2//EN" "http://gramps-project.org/xml/1.7.2/grampsxml.dtd">
<database xmlns="http://gramps-project.org/xml/1.7.2/"><header><created date="2026-10-05" version="6.0.0"/></header><people/></database>`

func compressedTree(t *testing.T, content string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	w := gzip.NewWriter(&buffer)
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestBackupAuditUsesSavedPathsAndSharedReferences(t *testing.T) {
	xml := strings.Replace(validTreeXML, "</header><people/>", `<mediapath>C:\tree\media</mediapath></header><objects>
<object handle="m1" id="O1"><file src="scans/photo.jpg"/></object>
<object handle="m2" id="O2"><file src="C:\tree\media\scans\photo.jpg"/></object>
<object handle="m3" id="O3"><file src="other/photo.jpg"/></object>
<object handle="m4" id="O4"><file src="D:\outside\photo.jpg"/></object>
<object handle="m5" id="O5"/></objects>`, 1)
	file := filepath.Join(t.TempDir(), "tree.gramps")
	if err := os.WriteFile(file, compressedTree(t, xml), 0600); err != nil {
		t.Fatal(err)
	}
	tree, err := inspectTreeExport(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	audit := auditBackupMedia(tree, map[string]int{"scans/photo.jpg": 2, "unrelated/photo.jpg": 1})
	if len(tree.media) != 5 || audit.UniquePaths != 3 || audit.MatchedPaths != 1 || audit.MissingCount != 3 || audit.SharedReferences != 1 || audit.Complete {
		t.Fatalf("incorrect saved-path audit: %#v", audit)
	}
	encoded, _ := json.Marshal(audit)
	for _, detail := range []string{"other/photo.jpg", "outside/photo.jpg", "m3", "m4", "m5", "unrelated/photo.jpg"} {
		if !strings.Contains(string(encoded), detail) {
			t.Fatalf("missing issue detail %q: %s", detail, encoded)
		}
	}
}

// testdata/gramps-6.0.8-export.xml is the unmodified output of the pinned
// Gramps 6.0.8 exporter (gramps/plugins/export/exportxml.py XmlWriter, without
// compression) for a disposable SQLite tree holding only synthetic media
// records, with the media base path set to /srv/gramps/media.
func TestTreeExportReadsPinnedExporterMediaPath(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "gramps-6.0.8-export.xml"))
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{"plain": data, "compressed": compressedTree(t, string(data))} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "tree.gramps")
			if err := os.WriteFile(file, body, 0600); err != nil {
				t.Fatal(err)
			}
			tree, err := inspectTreeExport(t.Context(), file)
			if err != nil {
				t.Fatal(err)
			}
			if tree.mediaPath != "/srv/gramps/media" || len(tree.media) != 4 || tree.media[0].Handle != "104cc0e182a77846acf024e0c574" || tree.media[0].GrampsID != "O0001" {
				t.Fatalf("incorrect exporter header or media: %#v", tree)
			}
			audit := auditBackupMedia(tree, map[string]int{"scans/register-1901.jpg": 1, "letters/example-letter.pdf": 1})
			if audit.UniquePaths != 3 || audit.MatchedPaths != 2 || audit.MissingCount != 1 || audit.SharedReferences != 1 {
				t.Fatalf("absolute originals under the media path were not matched: %#v", audit)
			}
		})
	}
}

func TestTreeExportValidation(t *testing.T) {
	validGzip := compressedTree(t, validTreeXML)
	badChecksum := bytes.Clone(validGzip)
	badChecksum[len(badChecksum)-8] ^= 1
	cases := []struct {
		name  string
		body  []byte
		valid bool
	}{
		{"plain Gramps XML", []byte(validTreeXML), true},
		{"compressed Gramps XML", validGzip, true},
		{"empty", nil, false},
		{"gzip prefix only", []byte{0x1f, 0x8b, 1, 2}, false},
		{"truncated gzip", validGzip[:len(validGzip)-4], false},
		{"bad gzip checksum", badChecksum, false},
		{"invalid XML", []byte("<?xml this is not XML"), false},
		{"truncated XML", []byte(strings.TrimSuffix(validTreeXML, "</database>")), false},
		{"compressed non-Gramps XML", compressedTree(t, "<html/>"), false},
		{"wrong namespace", []byte(strings.ReplaceAll(validTreeXML, "gramps-project.org/xml/", "example.com/xml/")), false},
		{"missing header", []byte(`<database xmlns="http://gramps-project.org/xml/1.7.2/"/>`), false},
		{"missing creation metadata", []byte(strings.ReplaceAll(validTreeXML, ` version="6.0.0"`, "")), false},
		{"second header", []byte(strings.Replace(validTreeXML, "<people/>", `<header><created date="2026-10-05" version="6.0.0"/></header>`, 1)), false},
		{"second mediapath", []byte(strings.Replace(validTreeXML, "</header>", "<mediapath>a</mediapath><mediapath>b</mediapath></header>", 1)), false},
		{"nested foreign element", []byte(strings.Replace(validTreeXML, "<people/>", `<people><person xmlns="http://example.com/other"/></people>`, 1)), false},
		{"text before root", []byte(strings.Replace(validTreeXML, "<database", "invalid<database", 1)), false},
		{"extra root", []byte(validTreeXML + `<database xmlns="http://gramps-project.org/xml/1.7.2/"/>`), false},
		{"trailing text", []byte(validTreeXML + "invalid"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tree.gramps")
			if err := os.WriteFile(path, tc.body, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := inspectTreeExport(t.Context(), path); (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
}

func TestMediaArchiveChecksEntryIntegrity(t *testing.T) {
	var buffer bytes.Buffer
	w := zip.NewWriter(&buffer)
	if _, err := w.Create("scans/"); err != nil {
		t.Fatal(err)
	}
	file, err := w.CreateHeader(&zip.FileHeader{Name: "scans/photo.jpg", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprint(file, "photo-content"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	valid := buffer.Bytes()
	corrupt := bytes.Clone(valid)
	index := bytes.Index(corrupt, []byte("photo-content"))
	if index < 0 {
		t.Fatal("missing stored photo data")
	}
	corrupt[index] ^= 1
	for _, tc := range []struct {
		name  string
		body  []byte
		valid bool
	}{{"valid", valid, true}, {"corrupt entry", corrupt, false}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "media.zip")
			if err := os.WriteFile(path, tc.body, 0600); err != nil {
				t.Fatal(err)
			}
			files, _, err := inspectMediaArchive(t.Context(), path)
			if (err == nil) != tc.valid || tc.valid && files != 1 {
				t.Fatalf("files=%d, valid=%v, error=%v", files, tc.valid, err)
			}
		})
	}
}

func TestMediaArchiveDeadlineIncludesCreationAndPolling(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delay, response := 40*time.Millisecond, `{"task":{"id":"t1"}}`
		if r.Method == "GET" {
			delay, response = 80*time.Millisecond, `{"task_id":"t1","state":"SUCCESS","result_object":{"file_name":"archive.zip"}}`
		}
		select {
		case <-r.Context().Done():
		case <-time.After(delay):
			testcheck.Check(t).Result(fmt.Fprint(w, response))
		}
	}))
	defer srv.Close()
	client, _, _ := gramps.New(gramps.Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	ready, err := prepareMediaArchive(context.Background(), client, 100*time.Millisecond)
	if ready != nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "server-job get t1") {
		t.Fatalf("media creation extended the job deadline: ready=%v, err=%v", ready, err)
	}
}

func TestMediaArchiveWithoutFileNameKeepsJobID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := `{"task":{"id":"t1"}}`
		if r.Method == "GET" {
			response = `{"task_id":"t1","state":"SUCCESS","result_object":{"url":"/api/media/archive/a.zip"}}`
		}
		testcheck.Check(t).Result(fmt.Fprint(w, response))
	}))
	defer srv.Close()
	client, _, _ := gramps.New(gramps.Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	ready, err := prepareMediaArchive(t.Context(), client, time.Second)
	if ready != nil || err == nil || !strings.Contains(err.Error(), "file name; inspect with grmps server-job get t1") {
		t.Fatalf("unusable archive result lost its job ID: ready=%v, err=%v", ready, err)
	}
}

func backupServer(t *testing.T, tree func(http.ResponseWriter)) *gramps.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/transactions/history/":
			testcheck.Check(t).Result(fmt.Fprint(w, "[]"))
		case "GET /api/exporters/gramps/file":
			tree(w)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(srv.Close)
	client, _, err := gramps.New(gramps.Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestInterruptedBackupLeavesNoFile(t *testing.T) {
	export := compressedTree(t, validTreeXML)
	client := backupServer(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Length", fmt.Sprint(len(export)))
		testcheck.Check(t).Result(w.Write(export[:len(export)/2]))
		// Closing the connection early truncates the declared body.
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			testcheck.Check(t).Error(conn.Close())
		}
	})
	dir := filepath.Join(t.TempDir(), "backups")
	result, err := Tree(context.Background(), client, TreeOptions{Directory: dir, NoMedia: true, MaxWait: time.Second})
	if result != nil || err == nil || !strings.Contains(err.Error(), "export tree") {
		t.Fatalf("interrupted export reported a backup: result=%v, err=%v", result, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("interrupted export left a file: %v %v", entries, err)
	}
}

func TestBackupsInTheSameMillisecondGetDistinctNames(t *testing.T) {
	export := compressedTree(t, validTreeXML)
	client := backupServer(t, func(w http.ResponseWriter) { testcheck.Check(t).Result(w.Write(export)) })
	dir := t.TempDir()
	now := func() time.Time { return time.Date(2026, 10, 5, 12, 0, 0, 123456789, time.UTC) }
	var trees []string
	for range 2 {
		result, err := Tree(context.Background(), client, TreeOptions{Directory: dir, NoMedia: true, MaxWait: time.Second, now: now})
		if err != nil {
			t.Fatal(err)
		}
		trees = append(trees, filepath.Base(result.Tree))
	}
	if trees[0] != "tree-20261005T120000.123Z.gramps" || trees[1] != "tree-20261005T120000.123Z-2.gramps" {
		t.Fatal("colliding backup names", trees)
	}
	for _, name := range trees {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(data, export) {
			t.Fatal("backup replaced or truncated", name, err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatal("partial file leaked", entries, err)
	}
}
