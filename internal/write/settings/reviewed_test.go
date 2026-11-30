package settings

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/write"
)

// applyReviewed applies flow under a fresh write lock, bound to the review
// hash of plan.
func applyReviewed[P write.PreviewedPlan](t *testing.T, flow write.Reviewed[P], writer gramps.Writer, plan P) (write.Result, error) {
	t.Helper()
	hash, err := plan.ReviewHash()
	if err != nil {
		t.Fatal(err)
	}
	runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
	return flow.Run(t.Context(), runtime, write.Review{Expect: hash, Required: true})
}
