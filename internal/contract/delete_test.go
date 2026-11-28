package contract_test

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestNativeDeletionReceiptContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	t.Run("ordinary CLI deletion", func(t *testing.T) {
		note := s.written(t, "", "notes", "create", "--text", "Reviewed native deletion", "--type", "Research")
		result := s.confirmed(t, "", "notes", "delete", note.Str("handle"), "--result", "diff")
		if result.Str("outcome") != "deleted" || result["verified"] != true || len(resource.List(result["affected"])) != 1 {
			t.Fatal("native DELETE receipt not accepted and verified", result)
		}
	})
	t.Run("unlinked note deletion removes the note from its owners", func(t *testing.T) {
		person := s.written(t, "", "people", "create", "--given", "Unlink subject")
		event := s.written(t, "", "events", "create", "--type", "Residence", "--date", "1879", "--to", "person:"+person.Str("handle"))
		note := s.written(t, "", "notes", "create", "--text", "Original date: 1879", "--to", "event:"+event.Str("handle"), "--to", "person:"+person.Str("handle"))
		result := s.confirmed(t, "", "notes", "delete", note.Str("handle"), "--unlink", "--result", "diff")
		if result.Str("outcome") != "deleted" || result["verified"] != true || len(resource.List(result["affected"])) != 3 {
			t.Fatal("native note deletion did not report and verify its owner cleanup", result)
		}
		for _, owner := range []resource.Object{s.stored(t, resource.People, person.Str("handle")), s.stored(t, resource.Events, event.Str("handle"))} {
			if len(resource.HandleValues(owner, "note_list")) != 0 {
				t.Fatal("owner kept the deleted note", owner)
			}
		}
	})
	t.Run("foreign backlink before request produces native related effects", func(t *testing.T) {
		source := s.written(t, "", "sources", "create", "--set", "title=Delete this source")
		preservedSource := s.written(t, "", "sources", "create", "--set", "title=Retain this source")
		person := s.written(t, "", "people", "create", "--given", "Delete effects subject")
		retainedCitation := s.written(t, "", "citations", "create", "--source", preservedSource.Str("handle"), "--set", "page=Retained evidence", "--to", "person:"+person.Str("handle"))
		foreignHandle := "foreign-delete-citation"
		target, _ := url.Parse(s.base[1])
		reverse := httputil.NewSingleHostReverseProxy(target)
		var dispatches atomic.Int32
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "DELETE" && r.URL.Path == "/api/sources/"+source.Str("handle") {
				dispatches.Add(1)
				// A separate client writes after every CLI review/backlink check,
				// without changing the disposable native server's implementation.
				body, err := resource.Encode(resource.Object{"_class": "Citation", "handle": foreignHandle, "source_handle": source.Str("handle"), "page": "Foreign evidence"})
				if err == nil {
					_, err = s.writer.Do(r.Context(), gramps.Request{Method: "POST", Path: "citations/", Body: body})
				}
				if err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
				before := s.stored(t, resource.People, person.Str("handle"))
				after, _ := resource.Clone(before)
				after["citation_list"] = append(resource.HandleValues(before, "citation_list"), foreignHandle)
				if _, err := testWriteRuntime(t, s.writer).Execute(r.Context(), []write.Step{{Type: resource.People, Before: before, After: after}}); err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
			}
			reverse.ServeHTTP(w, r)
		}))
		defer proxy.Close()
		writer := s.connect(t, proxy.URL, 5*time.Second)
		deletion := write.DeleteOptions{Kind: resource.Sources, Refs: []string{source.Str("handle")}, DryRun: true}
		preview, err := testWriteRuntime(t, writer).Delete(t.Context(), deletion)
		if err != nil {
			t.Fatal(err)
		}
		deletion.Expect, deletion.DryRun = preview.Value.(write.DeletePreview).ReviewHash, false
		result, err := testWriteRuntime(t, writer).Delete(t.Context(), deletion)
		if err != nil || result.Outcome.Outcome != "deleted" || !result.Outcome.Verified || len(result.Outcome.Affected) != 3 || len(result.Diff) != 3 || dispatches.Load() != 1 {
			t.Fatal("related native changes were hidden or not verified", result, err, dispatches.Load())
		}
		seen := map[string]string{}
		for _, effect := range result.Outcome.Affected {
			if !effect.Verified {
				t.Fatal("unchecked native effect", effect)
			}
			seen[effect.Handle] = string(effect.Outcome)
		}
		if seen[source.Str("handle")] != "deleted" || seen[foreignHandle] != "deleted" || seen[person.Str("handle")] != "updated" {
			t.Fatal("wrong native affected records", seen)
		}
		current := s.stored(t, resource.People, person.Str("handle"))
		if !slices.Equal(resource.HandleValues(current, "citation_list"), []string{retainedCitation.Str("handle")}) || current.Obj("primary_name").Str("first_name") != "Delete effects subject" {
			t.Fatal("unrelated evidence or metadata lost", current)
		}
	})
}
