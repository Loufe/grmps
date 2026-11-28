package media

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
)

func fileChecksum(data []byte) string { sum := md5.Sum(data); return hex.EncodeToString(sum[:]) }

// testSession acquires a session on writer under a private lock.
func testSession(t *testing.T, writer gramps.Writer) *write.Session {
	t.Helper()
	session, err := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock")).Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	return session
}

func TestMediaReplacementVerificationAndRecovery(t *testing.T) {
	for _, mode := range []string{"verified", "same file", "ETag conflict", "lost response", "lost conflict", "wrong download", "missing restored"} {
		t.Run(mode, func(t *testing.T) {
			oldBytes, newBytes := []byte("old original"), []byte("new original")
			if mode == "same file" || mode == "missing restored" {
				newBytes = oldBytes
			}
			file := filepath.Join(t.TempDir(), "new.txt")
			if err := os.WriteFile(file, newBytes, 0600); err != nil {
				t.Fatal(err)
			}
			snapshot, err := stagedfile.SnapshotFile(t.Context(), file, fileinput.FileDigest{}, "")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { testcheck.Check(t).Error(snapshot.Close()) }()
			before := resource.Object{"handle": "abc", "gramps_id": "O1", "path": "old.txt", "mime": "text/plain", "checksum": fileChecksum(oldBytes), "desc": "Retained caption", "citation_list": []any{"c1"}, "unknown": map[string]any{"native": 9007199254740993}, "change": 1}
			before, _ = resource.Clone(before)
			stored, _ := resource.Clone(before)
			fixture := &replacementServer{t: t, mode: mode, before: before, stored: stored, remote: bytes.Clone(oldBytes), missing: mode == "missing restored", newBytes: newBytes}
			writer := writetest.Writer(t, fixture.ServeHTTP)
			result, err := replaceMediaOriginal(t.Context(), testSession(t, writer), before, snapshot, ReplaceOptions{MIME: "text/plain", Missing: fixture.missing})
			fixture.state.Lock()
			defer fixture.state.Unlock()
			fixture.assertOutcome(result, err)
		})
	}
}

func TestReplacementWorkflowChecksBackupsBeforeDispatchAndRetainsRecovery(t *testing.T) {
	for _, mode := range []string{"bad backup bytes", "conditional rejection", "lost unchanged", "uncertain dispatch"} {
		t.Run(mode, func(t *testing.T) {
			old := []byte("Original transcript")
			fixture := &replacementWorkflowServer{t: t, mode: mode, old: old}
			writer := writetest.Writer(t, fixture.ServeHTTP)
			dir := t.TempDir()
			file, backup := filepath.Join(dir, "new.txt"), filepath.Join(dir, "backup.txt")
			if err := os.WriteFile(file, []byte("New transcript"), 0600); err != nil {
				t.Fatal(err)
			}
			runtime := write.NewRuntime(writer, filepath.Join(dir, "write.lock"))
			options := ReplaceOptions{Ref: "handle:m", File: file, Backup: backup}
			if _, err := Replace(t.Context(), runtime, options); err == nil {
				t.Fatal("unauthorized replacement was accepted")
			}
			options.Overwrite = true
			if _, err := Replace(t.Context(), runtime, options); err == nil || !strings.Contains(err.Error(), "--expect") {
				t.Fatal("overwrite without a reviewed hash was accepted", err)
			}
			options.DryRun = true
			preview, err := Replace(t.Context(), runtime, options)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(backup + ".json"); !os.IsNotExist(err) {
				t.Fatal("preview created a recovery file", err)
			}
			options.DryRun, options.Expect = false, strings.Repeat("0", 64)
			if _, err := Replace(t.Context(), runtime, options); err == nil || !strings.Contains(err.Error(), "changed since review") {
				t.Fatal("stale review hash was accepted", err)
			}
			options.Expect = writetest.Document(t, preview.Value).Str("review_hash")
			_, err = Replace(t.Context(), runtime, options)
			if err == nil {
				t.Fatal("failed backup or dispatch succeeded")
			}
			metadata, readErr := os.ReadFile(backup + ".json")
			if readErr != nil || !bytes.Contains(metadata, []byte("Native qualification")) || !bytes.Contains(metadata, []byte("Retained caption")) {
				t.Fatal("backup lost retained native metadata", readErr)
			}
			fixture.mu.Lock()
			count := fixture.writes
			fixture.mu.Unlock()
			if mode == "bad backup bytes" {
				if count != 0 || !strings.Contains(err.Error(), "checksum") {
					t.Fatal("corrupt backup permitted replacement", count, err)
				}
				if _, err := os.Stat(backup); !os.IsNotExist(err) {
					t.Fatal("corrupt backup was retained as valid", err)
				}
				return
			}
			var failure *write.OutcomeError
			if !errors.As(err, &failure) || writetest.Document(t, failure.Details)["backup"] != backup || writetest.Document(t, failure.Details)["previous_record"] == nil || count != 1 {
				t.Fatal("replacement failure lost recovery metadata", err, count)
			}
			want := planmodel.Unchanged
			if mode == "uncertain dispatch" || mode == "lost unchanged" {
				want = planmodel.Uncertain
			}
			if failure.Result.Outcome != want {
				t.Fatal("dispatch certainty was misreported", failure.Result)
			}
			saved, readErr := os.ReadFile(backup)
			if readErr != nil || !bytes.Equal(saved, old) {
				t.Fatal("recovery backup was removed or changed", readErr)
			}
			if _, err := Replace(t.Context(), runtime, options); err == nil {
				t.Fatal("existing backup was overwritten")
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fixture.writes != count {
				t.Fatal("existing recovery file allowed another dispatch", fixture.writes)
			}
		})
	}
}

type replacementServer struct {
	t              *testing.T
	state          sync.Mutex
	mode           string
	before, stored resource.Object
	remote         []byte
	newBytes       []byte
	missing        bool
	puts           int
}

func (f *replacementServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.state.Lock()
	defer f.state.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /api/media/abc":
		testcheck.Check(f.t).Error(json.NewEncoder(w).Encode(f.stored))
	case "GET /api/media/abc/file":
		if f.missing && f.puts == 0 {
			w.WriteHeader(404)
			return
		}
		if f.mode == "wrong download" {
			fmtBytes := []byte("unexpected bytes")
			testcheck.Check(f.t).Result(w.Write(fmtBytes))
			return
		}
		testcheck.Check(f.t).Result(w.Write(f.remote))
	case "PUT /api/media/abc/file":
		f.puts++
		if r.Header.Get("If-Match") != strconv.Quote(f.before.Str("checksum")) {
			f.t.Error("conditional checksum missing", r.Header.Get("If-Match"))
		}
		if (r.URL.Query().Get("uploadmissing") == "true") != f.missing {
			f.t.Error("missing-file mode changed")
		}
		body, _ := io.ReadAll(r.Body)
		if !bytes.Equal(body, f.newBytes) {
			f.t.Error("snapshot bytes changed")
		}
		if f.mode == "ETag conflict" {
			w.WriteHeader(412)
			return
		}
		f.remote = body
		previous, _ := resource.Clone(f.stored)
		if !f.missing {
			f.stored["checksum"], f.stored["path"], f.stored["mime"], f.stored["change"] = fileChecksum(body), "new.txt", "text/plain", 2
		}
		if f.mode == "lost conflict" {
			f.stored["checksum"] = "concurrent"
		}
		if f.mode == "lost response" || f.mode == "lost conflict" {
			connection, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				f.t.Error(err)
				return
			}
			testcheck.Check(f.t).Error(connection.Close())
			return
		}
		if !f.missing {
			// Restoring a missing original returns an empty response.
			testcheck.Check(f.t).Error(json.NewEncoder(w).Encode([]resource.Object{grampsfake.Transaction(resource.Media, previous, f.stored)}))
		}
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
	}
}

func (f *replacementServer) assertOutcome(result write.Result, err error) {
	f.t.Helper()
	switch f.mode {
	case "verified", "missing restored", "lost response":
		summary, _ := result.Value.(ReplaceSummary)
		if err != nil || !result.Outcome.Verified || f.puts != 1 || len(result.Outcome.Affected) != 1 || !summary.FileVerification.Verified || summary.Handle != "abc" {
			f.t.Fatal("replacement failed verification", result, err, f.puts)
		}
		if record := result.Record; record["file_verification"] != nil || !f.missing && (record["checksum"] != fileChecksum(f.newBytes) || record["desc"] != "Retained caption" || record["_class"] != nil) {
			f.t.Fatal("replacement lost the rendered record or its new file fields", record)
		}
	case "same file":
		if err != nil || result.Outcome.Outcome != "unchanged" || f.puts != 0 {
			f.t.Fatal("no-op uploaded bytes", result, err, f.puts)
		}
	case "ETag conflict":
		var failure *write.OutcomeError
		var domain *fault.Error
		if !errors.As(err, &failure) || failure.Result.Outcome != "unchanged" || len(failure.Result.Affected) != 0 || !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode || f.puts != 1 {
			f.t.Fatal("conditional rejection mislabeled", err, f.puts)
		}
	default:
		var failure *write.OutcomeError
		if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || failure.Result.Verified || failure.Result.Affected[0].Handle != "abc" || writetest.Document(f.t, failure.Details)["expected_file"] == nil || f.puts != 1 {
			f.t.Fatal("replacement recovery lost", err, f.puts)
		}
	}
}

func TestReplacementRechecksTheReviewedRecordUnderTheLock(t *testing.T) {
	old := []byte("Original transcript")
	fixture := &replacementWorkflowServer{t: t, mode: "stale under lock", old: old}
	writer := writetest.Writer(t, fixture.ServeHTTP)
	dir := t.TempDir()
	file := filepath.Join(dir, "same.txt")
	if err := os.WriteFile(file, old, 0600); err != nil {
		t.Fatal(err)
	}
	runtime := write.NewRuntime(writer, filepath.Join(dir, "write.lock"))
	options := ReplaceOptions{Ref: "handle:m", File: file, Missing: true, DryRun: true}
	preview, err := Replace(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	options.DryRun, options.Expect = false, writetest.Document(t, preview.Value).Str("review_hash")
	_, err = Replace(t.Context(), runtime, options)
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	var domain *fault.Error
	if !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode || !strings.Contains(err.Error(), "changed since review") || fixture.writes != 0 {
		t.Fatal("a record changed before the lock was replaced", err, fixture.writes)
	}
	if fixture.reads != 2 {
		t.Fatal("the apply did not read the record exactly once under the lock", fixture.reads)
	}
}

type replacementWorkflowServer struct {
	t      *testing.T
	mu     sync.Mutex
	mode   string
	old    []byte
	reads  int
	writes int
}

func (f *replacementWorkflowServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /api/users/-/":
		testcheck.Check(f.t).Result(w.Write([]byte(`{"name":"owner","tree":"tree"}`)))
	case "GET /api/media/m":
		if f.writes > 0 && f.mode == "uncertain dispatch" {
			// Resolving the lost response cannot read the record either.
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		desc := "Retained caption"
		if f.mode == "stale under lock" && f.reads > 0 {
			desc = "External edit"
		}
		f.reads++
		body, err := resource.Encode(resource.Object{"handle": "m", "gramps_id": "O1", "path": "old.txt", "mime": "text/plain", "checksum": fileChecksum(f.old), "desc": desc, "future": "Native qualification"})
		if err != nil {
			f.t.Error(err)
		}
		testcheck.Check(f.t).Result(w.Write(body))
	case "GET /api/media/m/file":
		if f.mode == "bad backup bytes" {
			testcheck.Check(f.t).Result(w.Write([]byte("Corrupt download")))
		} else {
			testcheck.Check(f.t).Result(w.Write(f.old))
		}
	case "PUT /api/media/m/file":
		f.writes++
		if f.mode == "conditional rejection" {
			w.WriteHeader(http.StatusPreconditionFailed)
		} else {
			w.WriteHeader(http.StatusInternalServerError)
		}
	default:
		f.t.Errorf("unexpected replacement request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(404)
	}
}
