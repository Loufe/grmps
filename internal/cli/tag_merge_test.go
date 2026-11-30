package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestTagMergeMovesTaggedRecordsThenDeletesTag(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "tags", `{"handle":"t1","name":"Research","color":"#000000","priority":0}`)
	fake.SeedJSON(t, "tags", `{"handle":"t2","name":"research","color":"#000000","priority":1}`)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Parish register","tag_list":["t2"],"future":9007199254740993}`)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"Research","text":{"string":"Check","tags":[]},"tag_list":["t2","t1"]}`)
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"Research","text":{"string":"Other","tags":[]},"tag_list":["t1"]}`)

	if _, _, err := execute(t, "", append(base, "tags", "merge", "t1", "name:Research", "--dry-run")...); err == nil || !strings.Contains(err.Error(), "same tag") {
		t.Fatal("merging a tag into itself was allowed", err)
	}
	preview := executeImport(t, base, "tags", "merge", "name:Research", "name:research", "--dry-run")
	records := fmt.Sprint(preview["records"])
	if preview.Str("count") != "2" || !strings.Contains(records, "already_tagged:true gramps_id:N1") || !strings.Contains(records, "already_tagged:false gramps_id:S1") || strings.Contains(records, "N2") {
		t.Fatal("unexpected review", preview)
	}
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("dry run wrote")
	}

	out, diagnostics, err := execute(t, "", append(base, "tags", "merge", "name:Research", "name:research", "--expect", preview.Str("review_hash"))...)
	if err != nil || !strings.Contains(out, `"completed":3`) || !strings.Contains(out, `"verified":true`) {
		t.Fatal(out, diagnostics, err)
	}
	source := fake.Record(resource.Sources, "s1")
	if fmt.Sprint(source["tag_list"]) != "[t1]" || source.Str("title") != "Parish register" || source.Str("future") != "9007199254740993" {
		t.Fatal("source was not retagged losslessly", source)
	}
	if note := fake.Record(resource.Notes, "n1"); fmt.Sprint(note["tag_list"]) != "[t1]" || note.Obj("text").Str("string") != "Check" {
		t.Fatal("note already carrying the survivor was not deduplicated", note)
	}
	writes := requestCalls(mutations(fake.Requests()))
	if len(writes) != 3 || writes[2] != "DELETE /api/tags/t2" || fake.Record(resource.Tags, "t2") != nil || fake.Record(resource.Tags, "t1") == nil {
		t.Fatal("merged tag was not deleted last", writes)
	}
}

func TestTagMergePreflightsEveryPersonBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	for _, index := range []int{-1, 1} {
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "tags", `{"handle":"t1","name":"Survivor"}`)
			fake.SeedJSON(t, "tags", `{"handle":"t2","name":"Other"}`)
			fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","text":{"string":"Earlier move","tags":[]},"tag_list":["t2"]}`)
			fake.SeedJSON(t, "events", `{"handle":"e1","type":"Birth"}`)
			fake.SeedJSON(t, "events", `{"handle":"e2","type":"Birth"}`)
			fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"p1","primary_name":{"first_name":"Person"},"event_ref_list":[{"ref":"e1","role":"Primary"},{"ref":"e2","role":"Primary"}],"birth_ref_index":%d,"death_ref_index":-1,"tag_list":["t2"]}`, index))
			before := fake.Record(resource.People, "p1")
			for _, args := range [][]string{{"--dry-run"}, {"--expect", strings.Repeat("0", 64)}} {
				out, _, err := execute(t, "", append(append(base, "tags", "merge", "t1", "t2"), args...)...)
				if err == nil || !strings.Contains(err.Error(), "cannot retag person p1") || strings.Contains(out, `"can_apply":true`) {
					t.Fatal("unsupported person passed preflight", out, err)
				}
			}
			if len(mutations(fake.Requests())) != 0 || !reflect.DeepEqual(before, fake.Record(resource.People, "p1")) || fmt.Sprint(fake.Record(resource.Notes, "n1")["tag_list"]) != "[t2]" {
				t.Fatal("predictable refusal changed an earlier record")
			}
		})
	}
}

func TestTagMergeRechecksReviewAndStopsAtUncertainty(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"stale-review", "under-lock-change", "lost-response", "new-backlink"} {
		t.Run(mode, func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "tags", `{"handle":"t1","name":"Survivor"}`)
			fake.SeedJSON(t, "tags", `{"handle":"t2","name":"Other"}`)
			fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","text":{"string":"Retain evidence","tags":[]},"tag_list":["t2"]}`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var writes, tagReads atomic.Int32
			var applying atomic.Bool
			fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				// An apply prepares only under the lock, starting with its first read of t2.
				if applying.Load() && r.Method == "GET" && r.URL.Path == "/api/tags/t2" && tagReads.Add(1) == 1 && mode == "under-lock-change" {
					fake.SeedJSON(t, "events", `{"handle":"e1","type":"Birth"}`)
					fake.SeedJSON(t, "people", `{"handle":"p1","event_ref_list":[{"ref":"e1","role":"Primary"}],"birth_ref_index":-1,"death_ref_index":-1,"tag_list":["t2"]}`)
				}
				if r.Method == "PUT" {
					writes.Add(1)
					recorder := httptest.NewRecorder()
					next(recorder, r)
					if mode == "lost-response" {
						http.Error(w, "response lost after commit", 500)
						return
					}
					for key, values := range recorder.Header() {
						w.Header()[key] = values
					}
					w.WriteHeader(recorder.Code)
					testcheck.Check(t).Result(w.Write(recorder.Body.Bytes()))
					return
				}
				if writes.Load() > 0 && r.Method == "GET" && r.URL.Path == "/api/tags/t2" && mode == "new-backlink" {
					fake.SeedJSON(t, "sources", `{"handle":"s1","title":"New external link","tag_list":["t2"]}`)
				}
				if writes.Load() > 0 && r.Method == "GET" && r.URL.Path == "/api/notes/n1" && mode == "lost-response" {
					// Resolving the lost response cannot read the record either.
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				next(w, r)
			})
			preview := executeImport(t, base, "tags", "merge", "t1", "t2", "--dry-run")
			if mode == "stale-review" {
				fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","text":{"string":"External correction","tags":[]},"tag_list":["t2"]}`)
			}
			applying.Store(true)
			var output, diagnostic bytes.Buffer
			err := Run(ctx, "test", append(base, "tags", "merge", "t1", "t2", "--expect", preview.Str("review_hash")), Streams{Out: &output, Err: &diagnostic}, environment(t))
			if err == nil || fake.Record(resource.Tags, "t2") == nil {
				t.Fatal("failed merge deleted the losing tag", err, output.String())
			}
			if mode == "stale-review" || mode == "under-lock-change" {
				if mode == "under-lock-change" && !strings.Contains(err.Error(), "cannot retag person p1") {
					t.Fatal("under-lock preflight did not reject the unsupported person", err)
				}
				if writes.Load() != 0 || len(mutations(fake.Requests())) != 0 {
					t.Fatal("changed review wrote records", err)
				}
				return
			}
			assertTagMergeFailure(t, mode, &writes, err, &output)
		})
	}
}

func assertTagMergeFailure(t *testing.T, mode string, writes *atomic.Int32, err error, output *bytes.Buffer) {
	t.Helper()
	wantPending, wantCompleted, wantOutcome := "n1", "0", "uncertain"
	if mode == "new-backlink" {
		wantPending, wantCompleted, wantOutcome = "t2", "1", "partial"
	}
	var failure resource.Object
	if decodeErr := jsoninput.Decode(output.Bytes(), &failure); decodeErr != nil || writes.Load() != 1 || failure.Obj("details").Obj("pending").Str("handle") != wantPending {
		t.Fatal("failure lost the pending step or retried the write", decodeErr, output.String())
	}
	if failure.Obj("details").Str("completed") != wantCompleted || failure.Str("outcome") != wantOutcome || failure["verified"] != false || len(resource.List(failure.Obj("details")["remaining"])) == 0 {
		t.Fatal("failure concealed incomplete or uncertain work", err, output.String())
	}
}
