package cli

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/write"
)

func testWriteRuntime(t *testing.T, writer gramps.Writer) write.Runtime {
	t.Helper()
	return write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
}

// confirmedReview confirms an apply with the review hash of plan.
func confirmedReview(t *testing.T, plan write.PreviewedPlan) write.Review {
	t.Helper()
	hash, err := plan.ReviewHash()
	if err != nil {
		t.Fatal(err)
	}
	return write.Review{Expect: hash, Required: true}
}

func testSharedWriteLockPath(t *testing.T) string {
	t.Helper()
	path, err := connect.LockPath((&app{env: environment(t)}).connection(0))
	if err != nil {
		t.Fatal(err)
	}
	return path
}
