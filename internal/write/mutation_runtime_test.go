package write

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestMutationRuntimeFailuresReturnCauseWithoutWrites(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","text":{"string":"Changed elsewhere"}}`)
	before := resource.Object{"handle": "n", "gramps_id": "N1", "text": map[string]any{"string": "Original"}}
	after := resource.Object{"handle": "n", "gramps_id": "N1", "text": map[string]any{"string": "Intended"}}
	steps := []Step{{Type: resource.Notes, Before: before, After: after}}
	runtime := NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	for _, apply := range []func() error{
		func() error { _, err := runtime.Execute(t.Context(), steps); return err },
		func() error {
			_, err := runtime.ApplyMutationPlan(t.Context(), MutationPlan{Steps: steps}, false)
			return err
		},
	} {
		start := len(fake.Requests())
		err := apply()
		var conflict *fault.Error
		if !errors.As(err, &conflict) || conflict.Code != fault.StaleReviewCode {
			t.Fatal("stale execution lost typed cause", err)
		}
		found := false
		for _, request := range fake.Requests()[start:] {
			if request.Method == "GET" && request.Path == "/api/notes/n" {
				found = true
			}
		}
		if !found {
			t.Fatal("stale workflow did not read the target")
		}
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("stale runtime wrote", request)
		}
	}
	if status, err := lock.Inspect(runtime.LockPath); err != nil || status.Held {
		t.Fatal("failed runtime leaked lock", status, err)
	}
}
