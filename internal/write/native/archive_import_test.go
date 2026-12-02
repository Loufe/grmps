package native

import (
	"archive/zip"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Loufe/grmps/internal/resource/schema"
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

	"github.com/Loufe/grmps/internal/fault"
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
// A dispatched archive upload restores the listed members' files, storing
// the paths of file-name matches, then the job reports state and failures.
type archiveServer struct {
	t          *testing.T
	mu         sync.Mutex
	records    []resource.Object
	files      map[string]string
	members    map[string]string
	paths      map[string]string
	restore    []string
	state      string
	failures   int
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
					if path, renamed := s.paths[handle]; renamed {
						record["path"] = path
					}
				}
			}
		}
		w.WriteHeader(http.StatusAccepted)
		testcheck.Check(s.t).Result(fmt.Fprint(w, `{"task":{"id":"archive-job","href":"/api/tasks/archive-job"}}`))
	case r.Method == "GET" && r.URL.Path == "/api/tasks/archive-job":
		result := "null"
		if s.state == "SUCCESS" {
			result = fmt.Sprintf(`{"uploaded":%d,"failures":%d}`, len(s.restore), s.failures)
		}
		testcheck.Check(s.t).Result(fmt.Fprintf(w, `{"task_id":"archive-job","state":%q,"result_object":%s}`, s.state, result))
	default:
		http.Error(w, "unexpected archive request", 500)
	}
}

// newArchiveFixture has one missing original matched by checksum, one with an
// empty checksum matched by path, one with a Windows path matched by file
// name, one with a Windows path naming its member, two whose shared file name
// matches no member unambiguously, one missing original absent from the
// archive and one original that is present. The server stores the member's
// name as the path of both Windows paths, as releases reading backslashes
// literally do.
func newArchiveFixture(t *testing.T) (*archiveServer, gramps.Writer, string) {
	t.Helper()
	server := &archiveServer{
		t: t,
		records: []resource.Object{
			{"handle": "m1", "gramps_id": "O1", "path": "scans/alpha.jpg", "checksum": nativeMD5("alpha original"), "desc": "Alpha"},
			{"handle": "m2", "gramps_id": "O2", "path": "scans/beta.jpg", "checksum": "", "desc": "Beta"},
			{"handle": "m3", "gramps_id": "O3", "path": "scans/gamma.jpg", "checksum": nativeMD5("gamma original"), "desc": "Gamma"},
			{"handle": "m4", "gramps_id": "O4", "path": "scans/delta.jpg", "checksum": nativeMD5("delta original"), "desc": "Delta"},
			{"handle": "m5", "gramps_id": "O5", "path": `C:\Users\Example\Pictures\Epsilon.JPG`, "checksum": "", "desc": "Epsilon"},
			{"handle": "m6", "gramps_id": "O6", "path": "old/zeta.png", "checksum": "", "desc": "Zeta"},
			{"handle": "m7", "gramps_id": "O7", "path": "other/ZETA.png", "checksum": "", "desc": "Zeta copy"},
			{"handle": "m8", "gramps_id": "O8", "path": `scans\theta.jpg`, "checksum": "", "desc": "Theta"},
		},
		files:   map[string]string{"m4": "delta original"},
		members: map[string]string{"m1": "alpha original", "m2": "beta original", "m5": "epsilon original", "m8": "theta original"},
		paths:   map[string]string{"m5": "photos/epsilon.jpg", "m8": "scans/theta.jpg"},
		restore: []string{"m1", "m2", "m5", "m8"},
		state:   "SUCCESS",
	}
	http := httptest.NewServer(server)
	t.Cleanup(http.Close)
	_, writer, err := gramps.New(gramps.Config{URL: http.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":["ImportFile","ViewPrivate"]}`)) + ".signature"}}})
	if err != nil {
		t.Fatal(err)
	}
	var archive strings.Builder
	z := zip.NewWriter(&archive)
	for name, body := range map[string]string{"renamed/alpha.jpg": "alpha original", "scans/beta.jpg": "beta original", "photos/epsilon.jpg": "epsilon original", "new/zeta.png": "zeta original", "scans/theta.jpg": "theta original"} {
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
	members, paths := map[string]string{}, map[string]string{}
	for _, target := range plan.Media {
		members[target.Before.Str("handle")], paths[target.Before.Str("handle")] = target.Member, target.Path
	}
	if len(members) != 4 || members["m1"] != "renamed/alpha.jpg" || members["m2"] != "scans/beta.jpg" || members["m5"] != "photos/epsilon.jpg" || members["m8"] != "scans/theta.jpg" || plan.Media[1].Checksum != nativeMD5("beta original") {
		t.Fatal("archive matching selected the wrong originals", plan.Media)
	}
	targets := resource.List(plan.Summary["targets"])
	if paths["m1"] != "" || paths["m2"] != "" || paths["m5"] != "photos/epsilon.jpg" || targets[2].Str("path_after") != "photos/epsilon.jpg" || targets[2]["path_may_stay"] != nil {
		t.Fatal("archive matching predicted the wrong paths", paths, plan.Summary)
	}
	if paths["m8"] != "scans/theta.jpg" || targets[3].Str("path_after") != "scans/theta.jpg" || targets[3]["path_may_stay"] != true {
		t.Fatal("archive matching did not show that a Windows path naming its member may stay", plan.Summary)
	}
	unresolved := []string{}
	for _, record := range resource.List(plan.Summary["unresolved_records"]) {
		unresolved = append(unresolved, record.Str("handle"))
	}
	if !slices.Equal(plan.MissingBefore, []string{"m1", "m2", "m3", "m5", "m6", "m7", "m8"}) || plan.Summary.Str("archive_files") != "5" || plan.Summary.Str("restorable_records") != "4" || !slices.Equal(unresolved, []string{"m3", "m6", "m7"}) {
		t.Fatal("archive summary misreported missing originals", plan.MissingBefore, plan.Summary)
	}
}

func TestArchiveWindowsPathMatchWithDuplicateFileNames(t *testing.T) {
	// Releases that read backslashes literally leave the shared file name
	// unresolved, while those reading them as separators match the full path.
	entries := []nativeArchiveEntry{{Member: "nested/portrait.jpg"}, {Member: "other/portrait.jpg"}}
	var refused *fault.Error
	if matches, err := matchArchivePaths([]string{`nested\portrait.jpg`}, entries); !errors.As(err, &refused) || refused.Code != fault.AmbiguousCode {
		t.Fatal("a path the server releases match differently was not refused", matches, err)
	}
}

func TestNativeArchiveVerificationChecksMetadataAndOriginals(t *testing.T) {
	for _, mode := range []string{"verified", "path kept", "rename skipped", "rename skipped by a failure", "still missing", "metadata changed", "checksum changed", "different bytes"} {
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
			case "path kept":
				// Releases reading backslashes as separators keep the path.
				delete(server.paths, "m8")
			case "rename skipped":
				server.restore = []string{"m1", "m2"}
			case "rename skipped by a failure":
				server.restore, server.failures = []string{"m1", "m2"}, 1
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
			verification, err := verifyNativeArchive(t.Context(), client, plan, map[string]any{"failures": server.failures})
			want := map[string]string{"rename skipped by a failure": "reported 1 failed uploads, so skipped media m5, m8 may have failed", "still missing": "m1 is still missing", "metadata changed": "m1 metadata differs", "checksum changed": "m2 metadata differs after import (field checksum)", "different bytes": "media m2 original file differs"}[mode]
			switch mode {
			case "verified", "path kept":
				if err != nil || verification.VerifiedRecords != 4 || len(verification.SkippedRecords) != 0 || verification.RemainingMissingCount != 3 || !verification.MetadataVerified {
					t.Fatal("restored originals were not verified", verification, err)
				}
				return
			case "rename skipped":
				if err != nil || verification.VerifiedRecords != 2 || !slices.Equal(verification.SkippedRecords, []string{"m5", "m8"}) || verification.RemainingMissingCount != 5 {
					t.Fatal("a skipped file-name match was not reported", verification, err)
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
	for _, state := range []string{"SUCCESS", "SKIPPED", "FAILURE"} {
		t.Run(state, func(t *testing.T) {
			server, writer, file := newArchiveFixture(t)
			runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
			options := ImportOptions{Input: ImportInput{Operation: "media_archive", TargetTree: "one", File: file}, Job: job.NativeOptions{Wait: true, MaxWait: 5 * time.Second, PollInterval: time.Millisecond}, DryRun: true}
			preview, err := Import(t.Context(), runtime, options)
			if err != nil || server.dispatches != 0 {
				t.Fatal(err, server.dispatches)
			}
			switch state {
			case "SKIPPED":
				// The server keeps a different file at the file-name match's path.
				server.restore = []string{"m1", "m2"}
			case "FAILURE":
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
			if state != "FAILURE" {
				if err != nil || !result.Outcome.Verified || receipt.State != ReceiptVerified || !errors.Is(fenceErr, os.ErrNotExist) || len(result.Outcome.Affected) != 4 {
					t.Fatal("successful archive import was not verified", result.Outcome, receipt.State, err, fenceErr)
				}
				if skipped := result.Outcome.Affected[2]; skipped.Handle != "m5" || (skipped.Outcome == "unchanged") != (state == "SKIPPED") {
					t.Fatal("a file-name match was misreported", result.Outcome.Affected)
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
			if len(failure.Result.Affected) != 4 || server.files["m1"] != "alpha original" {
				t.Fatal("partial failure lost its affected media", failure.Result.Affected)
			}
			if _, err := Import(t.Context(), runtime, options); err == nil || server.dispatches != 1 {
				t.Fatal("archive import was repeated while its fence remained", err, server.dispatches)
			}
		})
	}
}
