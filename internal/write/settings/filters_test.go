package settings

import (
	"fmt"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestSavedFilterWorkflowRequiresReviewedCascadeAndChecksCatalog(t *testing.T) {
	var catalog resource.Object
	if err := jsoninput.Decode([]byte(`{"people":{"filters":[{"name":"Research","comment":"Evidence","function":"and","invert":false,"rules":[]},{"name":"Dependent","comment":"Retain until reviewed","function":"and","invert":false,"rules":[{"name":"MatchesFilter","values":["Research"]}]}],"rules":[{"rule":"MatchesFilter","labels":["Filter name:"],"types":[{"type":"filter","namespace":"Person"}]}],"future":9007199254740993}}`), &catalog); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	writes := 0
	lockPath := filepath.Join(t.TempDir(), "write.lock")
	writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"tree":"one","role":4}`))
		case "GET /api/filters/":
			body, err := resource.Encode(catalog)
			if err != nil {
				t.Error(err)
			}
			testcheck.Check(t).Result(w.Write(body))
		case "DELETE /api/filters/people/Research":
			writes++
			if !r.URL.Query().Has("force") {
				t.Error("reviewed cascade did not use native force deletion")
			}
			if status, err := lock.Inspect(lockPath); err != nil || !status.Held {
				t.Error("filter deletion did not hold its write lock", status, err)
			}
			catalog.Obj("people")["filters"] = []any{}
			testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
		default:
			t.Errorf("unexpected filter request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	})
	runtime := write.NewRuntime(writer, lockPath)
	options := SavedFilterOptions{Input: SavedFilterInput{Namespace: "people", Name: "Research", Action: "delete", Cascade: true}, DryRun: true}
	preview, err := SavedFilter(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	options.DryRun = false
	if _, err := SavedFilter(t.Context(), runtime, options); err == nil {
		t.Fatal("unreviewed dependent filters were deleted")
	}
	options.Expect = writetest.Document(t, preview.Value).Str("review_hash")
	mu.Lock()
	catalog.Obj("people")["outside"] = "Intervening research"
	mu.Unlock()
	if _, err := SavedFilter(t.Context(), runtime, options); err == nil {
		t.Fatal("changed filter catalog accepted the stale review")
	}
	mu.Lock()
	count := writes
	mu.Unlock()
	if count != 0 {
		t.Fatal("unreviewed deletion was dispatched", count)
	}
	options.DryRun, options.Expect = true, ""
	preview, err = SavedFilter(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	options.DryRun, options.Expect = false, writetest.Document(t, preview.Value).Str("review_hash")
	result, err := SavedFilter(t.Context(), runtime, options)
	if err != nil || !result.Outcome.Verified || result.Outcome.Outcome != "deleted" {
		t.Fatal("reviewed deletion failed verification", result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 1 || catalog.Obj("people").Str("future") != "9007199254740993" || catalog.Obj("people").Str("outside") != "Intervening research" {
		t.Fatal("cascade was repeated or changed unfamiliar catalog data", writes, catalog)
	}
}
