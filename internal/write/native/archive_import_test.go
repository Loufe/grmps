package native

import (
	"archive/zip"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

func nativeMD5(body string) string {
	sum := md5.Sum([]byte(body))
	return hex.EncodeToString(sum[:])
}

// archiveServer models native media records whose originals may be missing.
// A dispatched archive upload restores the listed members' files, then the
// job reports state.
type archiveServer struct {
	t          *testing.T
	mu         sync.Mutex
	records    []resource.Object
	files      map[string]string
	members    map[string]string
	restore    []string
	state      string
	dispatches int
}

func (s *archiveServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/users/-/":
		testcheck.Check(s.t).Result(fmt.Fprint(w, `{"name":"Archivist","tree":"one"}`))
	case r.Method == "GET" && r.URL.Path == "/api/media/":
		listed := []resource.Object{}
		for _, record := range s.records {
			if _, present := s.files[record.Str("handle")]; r.URL.Query().Get("filemissing") != "true" || !present {
				listed = append(listed, record)
			}
		}
		w.Header().Set("X-Total-Count", fmt.Sprint(len(listed)))
		testcheck.Check(s.t).Error(json.NewEncoder(w).Encode(listed))
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/media/") && strings.HasSuffix(r.URL.Path, "/file"):
		body, present := s.files[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/media/"), "/file")]
		if !present {
			http.Error(w, `{"message":"missing"}`, 404)
			return
		}
		testcheck.Check(s.t).Result(io.WriteString(w, body))
	case r.Method == "POST" && r.URL.Path == "/api/media/archive/upload/zip":
		s.dispatches++
		for _, handle := range s.restore {
			for _, record := range s.records {
				if record.Str("handle") == handle {
					body := s.members[handle]
					s.files[handle] = body
					record["checksum"] = nativeMD5(body)
				}
			}
		}
		w.WriteHeader(http.StatusAccepted)
		testcheck.Check(s.t).Result(fmt.Fprint(w, `{"task":{"id":"archive-job","href":"/api/tasks/archive-job"}}`))
	case r.Method == "GET" && r.URL.Path == "/api/tasks/archive-job":
		result := "null"
		if s.state == "SUCCESS" {
			result = `{"restored":` + fmt.Sprint(len(s.restore)) + `}`
		}
		testcheck.Check(s.t).Result(fmt.Fprintf(w, `{"task_id":"archive-job","state":%q,"result_object":%s}`, s.state, result))
	default:
		http.Error(w, "unexpected archive request", 500)
	}
}

// newArchiveFixture has one missing original matched by checksum, one with an
// empty checksum matched by path, one missing original absent from the
// archive and one original that is present.
func newArchiveFixture(t *testing.T) (*archiveServer, gramps.Writer, string) {
	t.Helper()
	server := &archiveServer{
		t: t,
		records: []resource.Object{
			{"handle": "m1", "gramps_id": "O1", "path": "scans/alpha.jpg", "checksum": nativeMD5("alpha original"), "desc": "Alpha"},
			{"handle": "m2", "gramps_id": "O2", "path": "scans/beta.jpg", "checksum": "", "desc": "Beta"},
			{"handle": "m3", "gramps_id": "O3", "path": "scans/gamma.jpg", "checksum": nativeMD5("gamma original"), "desc": "Gamma"},
			{"handle": "m4", "gramps_id": "O4", "path": "scans/delta.jpg", "checksum": nativeMD5("delta original"), "desc": "Delta"},
		},
		files:   map[string]string{"m4": "delta original"},
		members: map[string]string{"m1": "alpha original", "m2": "beta original"},
		restore: []string{"m1", "m2"},
		state:   "SUCCESS",
	}
	http := httptest.NewServer(server)
	t.Cleanup(http.Close)
	_, writer, err := gramps.New(gramps.Config{URL: http.URL, Timeout: 5 * time.Second, Version: "test", Tokens: gramps.Tokens{Access: "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":["ImportFile","ViewPrivate"]}`)) + ".signature"}})
	if err != nil {
		t.Fatal(err)
	}
	var archive strings.Builder
	z := zip.NewWriter(&archive)
	for name, body := range map[string]string{"renamed/alpha.jpg": "alpha original", "scans/beta.jpg": "beta original"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		testcheck.Check(t).Result(io.WriteString(w, body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "media.zip")
	if err := os.WriteFile(file, []byte(archive.String()), 0600); err != nil {
		t.Fatal(err)
	}
	return server, writer, file
}

func TestNativeArchivePreparationSelectsMissingOriginals(t *testing.T) {
	_, writer, file := newArchiveFixture(t)
	client := writer.Client()
	snapshot, err := stagedfile.SnapshotFile(t.Context(), file, fileinput.FileDigest{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(snapshot.Close()) }()
	plan, err := prepareNativeArchive(t.Context(), client, ImportInput{Operation: "media_archive", TargetTree: "one"}, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	members := map[string]string{}
	for _, target := range plan.Media {
		members[target.Before.Str("handle")] = target.Member
	}
	if len(members) != 2 || members["m1"] != "renamed/alpha.jpg" || members["m2"] != "scans/beta.jpg" || plan.Media[1].Checksum != nativeMD5("beta original") {
		t.Fatal("archive matching selected the wrong originals", plan.Media)
	}
	unresolved := resource.List(plan.Summary["unresolved_records"])
	if !slices.Equal(plan.MissingBefore, []string{"m1", "m2", "m3"}) || plan.Summary.Str("archive_files") != "2" || plan.Summary.Str("restorable_records") != "2" || len(unresolved) != 1 || unresolved[0].Str("handle") != "m3" {
		t.Fatal("archive summary misreported missing originals", plan.MissingBefore, plan.Summary)
	}
}

func TestNativeArchiveVerificationChecksMetadataAndOriginals(t *testing.T) {
	for _, mode := range []string{"verified", "still missing", "metadata changed", "checksum changed", "different bytes"} {
		t.Run(mode, func(t *testing.T) {
			server, writer, file := newArchiveFixture(t)
			client := writer.Client()
			snapshot, err := stagedfile.SnapshotFile(t.Context(), file, fileinput.FileDigest{}, "")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { testcheck.Check(t).Error(snapshot.Close()) }()
			plan, err := prepareNativeArchive(t.Context(), client, ImportInput{Operation: "media_archive", TargetTree: "one"}, snapshot)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "still missing":
				server.restore = []string{"m2"}
			case "metadata changed":
				server.records[0]["desc"] = "Edited elsewhere"
			case "checksum changed":
				server.members["m2"] = "beta corrupted"
			}
			server.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/media/archive/upload/zip", nil))
			if mode == "different bytes" {
				// Keep metadata and length unchanged to exercise SHA256 verification.
				server.files["m2"] = "Beta original"
			}
			verification, err := verifyNativeArchive(t.Context(), client, plan)
			want := map[string]string{"still missing": "m1 is still missing", "metadata changed": "m1 metadata differs", "checksum changed": "m2 metadata differs after import (field checksum)", "different bytes": "media m2 original file differs"}[mode]
			if mode == "verified" {
				if err != nil || verification.VerifiedRecords != 2 || verification.RemainingMissingCount != 1 || !verification.MetadataVerified {
					t.Fatal("restored originals were not verified", verification, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
		})
	}
}

func TestNativeArchiveImportPartialJobFailureRetainsFence(t *testing.T) {
	for _, state := range []string{"SUCCESS", "FAILURE"} {
		t.Run(state, func(t *testing.T) {
			server, writer, file := newArchiveFixture(t)
			runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
			options := ImportOptions{Input: ImportInput{Operation: "media_archive", TargetTree: "one", File: file}, Job: job.NativeOptions{Wait: true, MaxWait: 5 * time.Second, PollInterval: time.Millisecond}, DryRun: true}
			preview, err := Import(t.Context(), runtime, options)
			if err != nil || server.dispatches != 0 {
				t.Fatal(err, server.dispatches)
			}
			if state == "FAILURE" {
				// The job restores one original before failing.
				server.restore, server.state = []string{"m1"}, "FAILURE"
			}
			options.DryRun, options.Expect, options.Receipt = false, writetest.Document(t, preview.Value).Str("review_hash"), filepath.Join(t.TempDir(), "receipt.json")
			result, err := Import(t.Context(), runtime, options)
			receipt, readErr := ReadImportReceipt(t.Context(), options.Receipt)
			_, fenceErr := os.Stat(lock.FencePath(runtime.LockPath))
			if readErr != nil || server.dispatches != 1 {
				t.Fatal("archive import lost its receipt or repeated dispatch", readErr, server.dispatches)
			}
			if state == "SUCCESS" {
				if err != nil || !result.Outcome.Verified || receipt.State != ReceiptVerified || !errors.Is(fenceErr, os.ErrNotExist) || len(result.Outcome.Affected) != 2 {
					t.Fatal("successful archive import was not verified", result.Outcome, receipt.State, err, fenceErr)
				}
				return
			}
			var failure *write.OutcomeError
			if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || receipt.State != ReceiptFailed || fenceErr != nil {
				t.Fatal("partial archive failure was not left uncertain behind its fence", result.Outcome, receipt.State, err, fenceErr)
			}
			for _, affected := range failure.Result.Affected {
				if affected.Verified || affected.Outcome != "uncertain" {
					t.Fatal("partially restored media reported as verified", failure.Result.Affected)
				}
			}
			if len(failure.Result.Affected) != 2 || server.files["m1"] != "alpha original" {
				t.Fatal("partial failure lost its affected media", failure.Result.Affected)
			}
			if _, err := Import(t.Context(), runtime, options); err == nil || server.dispatches != 1 {
				t.Fatal("archive import was repeated while its fence remained", err, server.dispatches)
			}
		})
	}
}
