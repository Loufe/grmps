package cli

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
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

func TestBackupTransactionBoundariesAndMissingOriginals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                            string
		boundaries                      []string
		missing, unsupported, wantError bool
	}{
		{"stable shared originals", []string{"9007199254740993", "9007199254740993", "9007199254740993"}, false, false, false},
		{"changed during export", []string{"1", "2", "2"}, false, false, true},
		{"changed during media", []string{"1", "1", "2"}, false, false, true},
		{"missing original", []string{"1", "1", "1"}, true, false, true},
		{"history unavailable", nil, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", "token")
			var archive bytes.Buffer
			zw := zip.NewWriter(&archive)
			name := "photo.jpg"
			if tc.missing {
				name = "other/photo.jpg"
			}
			entry, _ := zw.Create(name)
			testcheck.Require(t).Result(fmt.Fprint(entry, "original"))
			testcheck.Require(t).Error(zw.Close())
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveServerVersion(t, w, r) {
					return
				}
				switch r.Method + " " + r.URL.Path {
				case "GET /api/transactions/history/":
					if r.URL.Query().Get("pagesize") != "1" || r.URL.Query().Get("sort") != "-id" {
						t.Error("boundary query is not limited to latest transaction")
					}
					if tc.unsupported {
						w.WriteHeader(403)
						return
					}
					testcheck.Check(t).Result(fmt.Fprintf(w, `[{"id":%s}]`, tc.boundaries[calls]))
					calls++
				case "GET /api/exporters/gramps/file":
					testcheck.Check(t).Result(fmt.Fprint(w, strings.Replace(validTreeXML, "<people/>", `<objects><object handle="m1" id="O1"><file src="photo.jpg"/></object><object handle="m2" id="O2"><file src="photo.jpg"/></object></objects>`, 1)))
				case "POST /api/media/archive/":
					testcheck.Check(t).Result(fmt.Fprint(w, `{"file_name":"archive.zip","url":"/api/media/archive/archive.zip"}`))
				case "GET /api/media/archive/archive.zip":
					testcheck.Check(t).Result(w.Write(archive.Bytes()))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer srv.Close()
			dir := filepath.Join(t.TempDir(), "backup")
			out, _, err := execute(t, "", "--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "backup", dir)
			var result resource.Object
			if (err != nil) != tc.wantError || jsoninput.Decode([]byte(out), &result) != nil || result["complete"] != !tc.wantError {
				t.Fatalf("wrong backup status: %v %s", err, out)
			}
			if strings.HasPrefix(tc.name, "changed") && ExitCode(err) != ExitConflict {
				t.Fatal("tree changed during backup was not a conflict", err)
			}
			files, _ := os.ReadDir(dir)
			if len(files) != 2 {
				t.Fatal("valid artifacts not retained", files)
			}
			if _, compared := result.Obj("transaction_check")["unchanged"].(bool); compared == tc.unsupported {
				t.Fatal("incorrect consistency evidence", result)
			}
			if tc.missing && result.Obj("media_audit").Str("missing_count") != "1" {
				t.Fatal("shared references counted as distinct missing originals", result)
			}
		})
	}
}

func TestBackupRemovesInvalidTreeBeforeStartingMedia(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		requests++
		if r.URL.Path == "/api/transactions/history/" {
			testcheck.Check(t).Result(fmt.Fprint(w, "[]"))
			return
		}
		if r.Method != "GET" || r.URL.Path != "/api/exporters/gramps/file" {
			t.Errorf("unexpected request after corrupt tree: %s %s", r.Method, r.URL.Path)
		}
		testcheck.Check(t).Result(w.Write([]byte{0x1f, 0x8b, 1, 2}))
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "backups")
	out, _, err := execute(t, "", "--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "backup", dir)
	files, readErr := os.ReadDir(dir)
	if err == nil || out != "" || requests != 2 || readErr != nil || len(files) != 0 {
		t.Fatalf("invalid backup reported success or kept output: err=%v, out=%q, requests=%d, files=%v, readErr=%v", err, out, requests, files, readErr)
	}
}

func TestBackupRemovesInvalidMediaAndKeepsValidTree(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/transactions/history/":
			testcheck.Check(t).Result(fmt.Fprint(w, "[]"))
		case "GET /api/exporters/gramps/file":
			testcheck.Check(t).Result(fmt.Fprint(w, validTreeXML))
		case "POST /api/media/archive/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"file_name":"archive.zip","url":"/api/media/archive/archive.zip"}`))
		case "GET /api/media/archive/archive.zip":
			testcheck.Check(t).Result(fmt.Fprint(w, "PKbroken"))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "backups")
	out, _, err := execute(t, "", "--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "backup", dir)
	files, readErr := os.ReadDir(dir)
	if err == nil || !strings.Contains(err.Error(), "tree saved to ") || !strings.Contains(out, `"complete":false`) || readErr != nil || len(files) != 1 || !strings.HasSuffix(files[0].Name(), ".gramps") {
		t.Fatalf("invalid media not removed or valid tree lost: err=%v, out=%q, files=%v, readErr=%v", err, out, files, readErr)
	}
}

func TestBackupMaxWaitBoundsDownloadWithLongerHTTPTimeout(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		if r.URL.Path == "/api/transactions/history/" {
			testcheck.Check(t).Result(fmt.Fprint(w, "[]"))
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
			testcheck.Check(t).Result(fmt.Fprint(w, validTreeXML))
		}
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "backups")
	out, _, err := execute(t, "", "--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json"),
		"--timeout", "1s", "backup", dir, "--no-media", "--max-wait", "20ms")
	if out != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("backup download exceeded max-wait: output=%s, err=%v", out, err)
	}
	files, readErr := os.ReadDir(dir)
	if readErr != nil || len(files) != 0 {
		t.Fatalf("timed-out backup kept incomplete output: files=%v, err=%v", files, readErr)
	}
}

func TestBackupMediaMirrorsOriginalsAndReportsFailures(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", grampsfake.Token)
	fake := grampsfake.New(t)
	fake.Seed(t, "media", resource.Object{"handle": "m1", "gramps_id": "O0001", "path": "scans/example.jpg", "checksum": "1a79a4d60de6718e8e5b326e338ae533"}, resource.Object{"handle": "m2", "gramps_id": "O0002", "path": "scans/missing.jpg", "checksum": "0"})
	fake.SeedFile(t, "m1", []byte("example"))
	directory := filepath.Join(t.TempDir(), "mirror")
	out, _, err := execute(t, "", "--url", fake.URL, "--config", filepath.Join(t.TempDir(), "session.json"), "backup", "media", directory, "--prune")
	if err == nil || !strings.Contains(err.Error(), "1 media originals could not be mirrored") {
		t.Fatal("missing server original was not reported", err)
	}
	var result map[string]any
	if decodeErr := jsoninput.Decode([]byte(out), &result); decodeErr != nil || result["complete"] != false || fmt.Sprint(result["downloaded"]) != "[scans/example.jpg]" {
		t.Fatal("result was not printed before the failure", out, decodeErr)
	}
	if data, err := os.ReadFile(filepath.Join(directory, "scans", "example.jpg")); err != nil || string(data) != "example" {
		t.Fatal("original was not mirrored", string(data), err)
	}
}
