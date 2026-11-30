package contract_test

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestSavedTaskContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	path := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","key":"question","task":{"title":"Find baptism","text":"Inspect registers","subjects":["person:$subject"]}},{"type":"person","key":"subject","input":{"primary_name":{"first_name":"Research subject"}}}]}`
	s.command(t, "", "reconcile", "prepare", "--input", input, "--output", path)
	s.command(t, "", "reconcile", "apply", path)
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	task := s.stored(t, resource.Sources, plan.Results["question"].Handle)
	subject := s.stored(t, resource.People, plan.Results["subject"].Handle)
	if len(resource.HandleValues(task, "note_list")) != 1 || len(resource.HandleValues(subject, "note_list")) != 1 {
		t.Fatal("native task subjects missing", task, subject)
	}
	result := s.command(t, "", "reconcile", "apply", path)
	if result.Str("outcome") != "unchanged" {
		t.Fatal("completed task resume changed tree", result)
	}
}
