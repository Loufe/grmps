package reconcile

import (
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestSavedMergeRejectsEditAfterCheckpoint(t *testing.T) {
	for _, edit := range []struct{ name, handle, field string }{
		{"new discard", "source-b", "title"},
		{"survivor correction within discard limit", "source-a", "author"},
	} {
		t.Run(edit.name, func(t *testing.T) {
			ctx := t.Context()
			fake, runtime, path := newCheckpointMerge(t)
			edited := false
			files := planFiles{save: func(path string, data []byte) error {
				if err := (planFiles{}).write(path, data); err != nil {
					return err
				}
				saved, err := Load(ctx, path)
				if err != nil {
					return err
				}
				if !edited && saved.Merges[0].Pending != nil {
					record := fake.Record(resource.Sources, edit.handle)
					record[edit.field] = "Concurrent correction"
					fake.Seed(t, "sources", record)
					edited = true
				}
				return nil
			}}
			_, err := Run(ctx, runtime, path, Options{ApplyOptions: ApplyOptions{BatchSize: 1, files: files}})
			var domain *fault.Error
			if !edited || !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode {
				t.Fatalf("expected a stale review after the checkpoint edit, got %v (edited %t)", err, edited)
			}
			assertUnsentMerge(t, fake, path)
		})
	}
}

func TestSavedMergeClearsIntentPublishedByFailedCheckpoint(t *testing.T) {
	fake, runtime, path := newCheckpointMerge(t)
	ctx := t.Context()
	syncErr := errors.New("directory sync failed after rename")
	files := planFiles{save: func(path string, data []byte) error {
		if err := (planFiles{}).write(path, data); err != nil {
			return err
		}
		saved, err := Load(ctx, path)
		if err == nil && saved.Merges[0].Pending != nil {
			return syncErr
		}
		return err
	}}
	_, err := Run(ctx, runtime, path, Options{ApplyOptions: ApplyOptions{BatchSize: 1, files: files}})
	if !errors.Is(err, syncErr) {
		t.Fatalf("expected the checkpoint error, got %v", err)
	}
	assertUnsentMerge(t, fake, path)
}

func newCheckpointMerge(t *testing.T) (*grampsfake.Server, write.Runtime, string) {
	t.Helper()
	ctx := t.Context()
	fake := grampsfake.New(t)
	fake.Seed(t, "sources",
		resource.Object{"handle": "source-a", "gramps_id": "S1", "title": "Register"},
		resource.Object{"handle": "source-b", "gramps_id": "S2", "title": "Register"},
	)
	runtime := write.NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	plan, err := Prepare(ctx, runtime.Client(), []planmodel.Operation{{Type: "source", Merge: &planmodel.MergeInput{Survivor: "S1", Other: "S2"}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(ctx, path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	return fake, runtime, path
}

func assertUnsentMerge(t *testing.T, fake *grampsfake.Server, path string) {
	t.Helper()
	for _, req := range fake.Requests() {
		if req.Method == http.MethodPost {
			t.Fatalf("unexpected POST to %s", req.Path)
		}
	}
	saved, err := Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.MergesCompleted != 0 || saved.Merges[0].Pending != nil {
		t.Fatalf("unsent merge recorded as attempted: %+v", saved.Merges[0])
	}
}
