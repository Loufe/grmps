package settings

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
)

func TestBookmarkStaleCatalogDanglingDeletionAndUncertainResponse(t *testing.T) {
	catalog := resource.Object{"people": []any{"missing", "first"}, "sources": []any{"retained"}, "future": map[string]any{"native": true}}
	writes := 0
	fail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","tree":"one"}`))
		case "/api/bookmarks/":
			body, _ := resource.Encode(catalog)
			testcheck.Check(t).Result(w.Write(body))
		case "/api/people/missing":
			w.WriteHeader(404)
		case "/api/people/first":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"first","gramps_id":"I0001","opaque":{"evidence":true}}`))
		case "/api/bookmarks/people/missing":
			writes++
			catalog["people"] = []any{"first"}
			if fail {
				w.WriteHeader(500)
			}
		default:
			t.Errorf("unexpected bookmark request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client, writer, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "opaque"}}})
	input := BookmarkInput{Kind: resource.People, Ref: "handle:missing", Action: "delete"}
	runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
	preview, err := Bookmark(t.Context(), runtime, BookmarkOptions{Input: input, DryRun: true})
	if err != nil || writes != 0 {
		t.Fatal("bookmark preview mutated the catalog", preview, err)
	}
	plan, err := prepareBookmark(t.Context(), client, input)
	if err != nil {
		t.Fatal(err)
	}
	catalog["future"] = map[string]any{"native": false}
	if _, err := Bookmark(t.Context(), runtime, BookmarkOptions{Input: input, Expect: writetest.Document(t, preview.Value).Str("review_hash")}); err == nil || writes != 0 {
		t.Fatal("runtime accepted a stale bookmark review", err, writes)
	}
	if _, err := applyReviewed(t, bookmarkWrite(input), writer, plan); err == nil || writes != 0 {
		t.Fatal("stale catalog was mutated", err)
	}
	result, err := Bookmark(t.Context(), runtime, BookmarkOptions{Input: input})
	if err != nil || !result.Outcome.Verified || !reflect.DeepEqual(catalog["sources"], []any{"retained"}) {
		t.Fatal("dangling deletion lost unrelated data", err)
	}
	if !reflect.DeepEqual(writetest.Document(t, result.Value)["before"], []any{"missing", "first"}) || !reflect.DeepEqual(writetest.Document(t, result.Value)["bookmarks"], []any{"first"}) {
		t.Fatal("unreviewed deletion did not report the list before it", result.Value)
	}
	preview, err = Bookmark(t.Context(), runtime, BookmarkOptions{Input: input, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err = Bookmark(t.Context(), runtime, BookmarkOptions{Input: input, Expect: writetest.Document(t, preview.Value).Str("review_hash")})
	if err != nil || result.Outcome.Outcome != "unchanged" || !result.Outcome.Verified || writes != 1 {
		t.Fatal("runtime sent an absent bookmark deletion", result, err, writes)
	}
	catalog["people"] = []any{"missing", "first"}
	fail = true
	plan, err = prepareBookmark(t.Context(), client, input)
	if err != nil {
		t.Fatal(err)
	}
	_, err = applyReviewed(t, bookmarkWrite(input), writer, plan)
	var failure *write.OutcomeError
	if err == nil || !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || len(failure.Result.Recovery) == 0 || writes != 2 {
		t.Fatal("uncertain deletion was retried or lost recovery", err, writes)
	}
}

func TestBookmarkImportAppendsBrowserOnlyHandlesAndReportsConflicts(t *testing.T) {
	fake := grampsfake.New(t)
	for _, handle := range []string{"a", "b", "c", "d"} {
		fake.Seed(t, "people", resource.Object{"handle": handle, "gramps_id": "I-" + handle})
	}
	fake.SeedBookmarks(t, "people", "a", "b", "native-only")
	fake.SeedBookmarks(t, "events", "kept")
	runtime := write.NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	input := BookmarkImportInput{Tree: "fake-tree", Lists: map[string][]string{"people": {"d", "b", "gone", "a", "c", "d"}}}
	if _, err := BookmarkImport(t.Context(), runtime, BookmarkImportOptions{Input: BookmarkImportInput{Tree: "other-tree", Lists: input.Lists}, DryRun: true}); err == nil {
		t.Fatal("imported browser bookmarks bound to another tree")
	}
	preview, err := BookmarkImport(t.Context(), runtime, BookmarkImportOptions{Input: input, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	document, _ := preview.Value.(bookmarkImportPreview)
	if len(document.Namespaces) == 0 {
		t.Fatal("import review listed no namespace", preview.Value)
	}
	people := document.Namespaces[0]
	if !reflect.DeepEqual(people.After, []string{"a", "b", "native-only", "d", "c"}) || !reflect.DeepEqual(people.Dangling, []string{"gone"}) || !reflect.DeepEqual(people.Duplicates, []string{"d"}) || !reflect.DeepEqual(people.NativeOnly, []string{"native-only"}) || !people.OrderConflict {
		t.Fatal("import review lost order or conflicts", people)
	}
	fake.SeedBookmarks(t, "people", "a", "b")
	if _, err := BookmarkImport(t.Context(), runtime, BookmarkImportOptions{Input: input, Expect: writetest.Document(t, preview.Value).Str("review_hash")}); err == nil || len(fake.Bookmarks(resource.People)) != 2 {
		t.Fatal("stale bookmark import was applied", err)
	}
	fake.SeedBookmarks(t, "people", "a", "b", "native-only")
	result, err := BookmarkImport(t.Context(), runtime, BookmarkImportOptions{Input: input, Expect: writetest.Document(t, preview.Value).Str("review_hash")})
	if err != nil || !result.Outcome.Verified || len(result.Outcome.Affected) != 2 || !reflect.DeepEqual(fake.Bookmarks(resource.People), []string{"a", "b", "native-only", "d", "c"}) || !reflect.DeepEqual(fake.Bookmarks(resource.Events), []string{"kept"}) {
		t.Fatal("import did not append in browser order", result, err, fake.Bookmarks(resource.People))
	}
	preview, err = BookmarkImport(t.Context(), runtime, BookmarkImportOptions{Input: input, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err = BookmarkImport(t.Context(), runtime, BookmarkImportOptions{Input: input, Expect: writetest.Document(t, preview.Value).Str("review_hash")})
	if err != nil || result.Outcome.Outcome != "unchanged" || !result.Outcome.Verified {
		t.Fatal("repeated import was not a verified no-op", result, err)
	}
}

func TestInterruptAfterBookmarkResponseFinishesVerification(t *testing.T) {
	notes := resource.Notes
	server := grampsfake.New(t)
	server.Seed(t, "notes", resource.Object{"handle": "n1", "gramps_id": "N1", "type": "Research", "text": resource.Object{"string": "kept", "tags": []any{}}, "tag_list": []any{}})
	lock := t.TempDir() + "/write.lock"
	preview, err := Bookmark(t.Context(), write.NewRuntime(server.Writer(), lock), BookmarkOptions{Input: BookmarkInput{Action: "add", Kind: notes, Ref: "N1"}, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	writer, ctx := writetest.CancelAfterWrite(server)
	result, err := Bookmark(ctx, write.NewRuntime(writer, lock), BookmarkOptions{Input: BookmarkInput{Action: "add", Kind: notes, Ref: "N1"}, Expect: writetest.Document(t, preview.Value).Str("review_hash")})
	if err != nil || ctx.Err() == nil || !result.Outcome.Verified {
		t.Fatal("interrupted bookmark was not verified", result.Outcome, err)
	}
}
