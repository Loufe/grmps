package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestBatchDeletionReviewsAllTargetsBeforeWriting(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"success", "changed", "referenced", "duplicate", "missing", "malformed hash"} {
		t.Run(mode, func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"Research","text":{"string":"First","tags":[]},"future":9007199254740993}`)
			fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"Research","text":{"string":"Second","tags":[]}}`)
			if mode == "success" {
				fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
					if r.Method == "DELETE" {
						release, err := lock.Write(context.Background(), testSharedWriteLockPath(t), lock.Owner{}, 0, nil)
						if err == nil {
							release()
							t.Error("batch released the shared lock during deletion")
						}
					}
					next(w, r)
				})
			}
			preview := executeImport(t, base, "notes", "delete", "N1", "N2", "--dry-run")
			if preview["can_apply"] != true || len(resource.List(preview["records"])) != 2 || len(mutations(fake.Requests())) != 0 {
				t.Fatal("invalid batch preview", preview)
			}
			refs, expect := []string{"N1", "N2"}, preview.Str("review_hash")
			switch mode {
			case "changed":
				changed := fake.Record(resource.Notes, "n2")
				changed["future"] = "new evidence"
				fake.Seed(t, "notes", changed)
			case "referenced":
				fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"note_list":["n2"]}}`)
			case "duplicate":
				refs = []string{"N1", "n1"}
			case "missing":
				refs = []string{"N1", "N99"}
			case "malformed hash":
				expect = "bad"
			}
			args := append(append(base, "notes", "delete"), refs...)
			out, _, err := execute(t, "", append(args, "--expect", expect)...)
			if mode == "success" {
				if err != nil || !strings.Contains(out, `"completed":2`) || !strings.Contains(out, `"verified":true`) || len(mutations(fake.Requests())) != 2 || len(fake.Records(resource.Notes)) != 0 {
					t.Fatal("batch failed", out, err)
				}
			} else if err == nil || len(mutations(fake.Requests())) != 0 || len(fake.Records(resource.Notes)) != 2 {
				t.Fatal("invalid batch sent a deletion", out, err)
			}
		})
	}
}

func TestBatchDeletionFailurePreservesConfirmedAndUncertainHandles(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"rejected", "lost response", "new backlink"} {
		t.Run(mode, func(t *testing.T) {
			fake, base := recordServer(t)
			for _, handle := range []string{"n1", "n2", "n3"} {
				fake.Seed(t, "notes", resource.Object{"handle": handle, "gramps_id": strings.ToUpper(handle), "text": resource.Object{"string": handle, "tags": []any{}}})
			}
			attempts := 0
			var lost atomic.Bool
			fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if lost.Load() && r.URL.Path == "/api/notes/n2" {
					// Resolving the lost response cannot read the record either.
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				if r.Method != "DELETE" {
					next(w, r)
					return
				}
				attempts++
				if r.URL.Path == "/api/notes/n2" {
					if mode == "rejected" {
						http.Error(w, "rejected", http.StatusForbidden)
						return
					}
					next(httptest.NewRecorder(), r)
					lost.Store(true)
					http.Error(w, "response lost", http.StatusInternalServerError)
					return
				}
				next(w, r)
				if mode == "new backlink" {
					fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","note_list":["n2"]}`)
				}
			})
			out, diagnostic, err := execute(t, "", append(base, confirmedArgs(t, base, "notes", "delete", "N1", "N2", "N3", "--error-format", "json")...)...)
			var receipt resource.Object
			var reported resource.Object
			if err == nil || jsoninput.Decode([]byte(out), &receipt) != nil || jsoninput.Decode([]byte(diagnostic), &reported) != nil || receipt.Str("outcome") != reported.Str("outcome") {
				t.Fatal("failure receipt missing", out, diagnostic, err)
			}
			affected := resource.List(receipt["affected"])
			wantAttempts, wantAffected, wantOutcome := 2, 1, "partial"
			if mode == "new backlink" {
				wantAttempts = 1
			}
			if mode == "lost response" {
				wantAffected, wantOutcome = 2, "uncertain"
			}
			if attempts != wantAttempts || len(affected) != wantAffected || receipt.Str("outcome") != wantOutcome || affected[0].Str("handle") != "n1" || affected[0]["verified"] != true || receipt.Obj("details").Str("completed") != "1" || fake.Record(resource.Notes, "n3") == nil {
				t.Fatal("incorrect partial receipt", diagnostic, attempts)
			}
			if mode == "lost response" && (affected[1].Str("handle") != "n2" || affected[1].Str("outcome") != "uncertain" || affected[1]["verified"] != false) {
				t.Fatal("uncertain deletion mislabeled", diagnostic)
			}
		})
	}
}

func TestBatchFailureTextShowsPendingAndUnfinishedRecords(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, id := range []string{"N1", "N2", "N3"} {
		fake.Seed(t, "notes", resource.Object{"handle": "native-" + id, "gramps_id": id, "text": resource.Object{"string": id, "tags": []any{}}})
	}
	fake.Override("DELETE /api/notes/native-N2", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		http.Error(w, "rejected", http.StatusForbidden)
	})
	args := confirmedArgs(t, base, "notes", "delete", "N1", "N2", "N3")
	out, _, err := execute(t, "", append(append(base, "--format", "text"), args...)...)
	for _, want := range []string{"outcome:", "partial", "note N1 deleted", "Completed 1 of 3 steps", "Remaining steps (2):", "delete note N2", "delete note N3"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in partial receipt:\n%s", want, out)
		}
	}
	if err == nil || fake.Record(resource.Notes, "native-N3") == nil {
		t.Fatal("failed batch did not stop after the refused deletion", out, err)
	}
}
