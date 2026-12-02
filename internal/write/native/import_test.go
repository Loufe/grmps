package native

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
)

func TestNativeImportRejectsNullSynchronousAndQueuedResults(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(fmt.Sprintf("queued=%t", queued), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /api/media/archive/upload/zip":
					testcheck.Check(t).Result(fmt.Fprint(w, `null`))
				case "GET /api/tasks/job-1":
					testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"job-1","state":"SUCCESS","result_object":null}`))
				default:
					t.Error("unexpected request", r.Method, r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			client, writer, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic"}}})
			if queued {
				parsed, err := waitNativeImport(t.Context(), job.Runtime{Client: client, PollInterval: time.Millisecond}, job.NativeResponse{JobID: "job-1"}, time.Second)
				if err == nil || parsed.Complete || parsed.JobID != "job-1" || parsed.JobStatus["state"] != "SUCCESS" {
					t.Fatal("null queued import result accepted or recovery ID lost", parsed, err)
				}
			} else {
				snapshot, err := stagedfile.SnapshotFile(t.Context(), writetest.OriginalFile(t, "synthetic"), fileinput.FileDigest{}, "")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { testcheck.Check(t).Error(snapshot.Close()) }()
				if _, err := nativeImportRequest(t.Context(), writer.Do, ImportInput{Operation: "media_archive"}, snapshot, false); err == nil {
					t.Fatal("null synchronous import result accepted")
				}
			}
		})
	}
}

// TestImportPlanReviewHashIsStable pins the review hash of saved receipts.
func TestImportPlanReviewHashIsStable(t *testing.T) {
	identity := endpoint.Identity{User: resource.Object{"name": "Synthetic <Admin> & Co", "id": json.Number("9007199254740993"), "email": nil}, Permissions: []string{"ImportFile", "ViewPrivate"}, Tree: "tree-1", Server: "https://gramps.example.invalid"}
	plan := ImportPlan{Input: ImportInput{Operation: "restore", File: "/synthetic/backup.gramps", Extension: "gramps", TargetTree: "tree-1"}, Identity: identity, Summary: resource.Object{"to_add": map[string]any{"people": "1"}}}
	if hash, err := plan.ReviewHash(); err != nil || hash != "4cee9194c6b28dd21561d96bb8650ad9e6100352bdebf6d38ac46a5c7df3aad5" {
		t.Fatal("native import review hash changed", hash, err)
	}
}
