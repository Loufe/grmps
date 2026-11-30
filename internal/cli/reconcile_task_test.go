package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestComposedTasksResumeEveryCreationWithoutDuplicates(t *testing.T) {
	t.Parallel()
	for _, failType := range []string{"tags", "notes", "sources", "people"} {
		t.Run(failType, func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Subject"},"note_list":[],"future":"keep"}`)
			var failed atomic.Bool
			var unreadable unreadableAfterLoss
			fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if unreadable.refuse(w, r) {
					return
				}
				if ((r.Method == "POST" && r.URL.Path == "/api/"+failType+"/") || (failType == "people" && r.Method == "PUT" && r.URL.Path == "/api/people/p")) && !failed.Swap(true) {
					next(httptest.NewRecorder(), r)
					unreadable.lose(r.URL.Path)
					http.Error(w, "lost committed response", http.StatusInternalServerError)
					return
				}
				next(w, r)
			})
			path := filepath.Join(t.TempDir(), "plan.json")
			input := `{"operations":[{"type":"source","key":"question","task":{"title":"Find baptism","text":"Inspect parish register","subjects":["person:I1"]}},{"type":"source","key":"other","task":{"title":"Find burial","text":"Check cemetery"}}]}`
			executeImport(t, base, "reconcile", "prepare", "--input", input, "--output", path)
			plan, err := reconcile.Load(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := execute(t, "", append(base, "reconcile", "apply", path, "--batch-size", "1")...); err == nil {
				t.Fatal("lost response accepted")
			}
			executeImport(t, base, "reconcile", "apply", path, "--batch-size", "1")
			if len(fake.Records(resource.Tags)) != 1 || len(fake.Records(resource.Notes)) != 2 || len(fake.Records(resource.Sources)) != 2 || fake.Record(resource.People, "p").Str("future") != "keep" {
				t.Fatal("duplicate task creation or lost metadata")
			}
			source := fake.Record(resource.Sources, plan.Results["question"].Handle)
			if source == nil || resource.AttributeValue(source, "Status") != "Open" {
				t.Fatal(source)
			}
			start := len(fake.Requests())
			executeImport(t, base, "reconcile", "apply", path, "--batch-size", "1")
			if len(mutations(fake.Requests()[start:])) != 0 {
				t.Fatal("completed resume wrote")
			}
			editPath := filepath.Join(t.TempDir(), "edit.json")
			edit := fmt.Sprintf(`{"operations":[{"type":"source","ref":%q,"task":{"status":"Done","text":"Found the baptism","subjects":[]}}]}`, source.Str("handle"))
			executeImport(t, base, "reconcile", "prepare", "--input", edit, "--output", editPath)
			executeImport(t, base, "reconcile", "apply", editPath, "--batch-size", "1")
			if resource.AttributeValue(fake.Record(resource.Sources, source.Str("handle")), "Status") != "Done" || len(resource.HandleValues(fake.Record(resource.People, "p"), "note_list")) != 0 {
				t.Fatal("task edit lost subjects/status")
			}
		})
	}
}
