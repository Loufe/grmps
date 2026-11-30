package cli

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestVerifiedOriginalsAreSkippedOnResumeAndRecheckedByAudit(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "scan.txt")
	if err := os.WriteFile(file, []byte("original evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	input := fmt.Sprintf(`{"operations":[{"type":"media","key":"m","upload":{"file":%q}}]}`, file)
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		command   string
		downloads int
	}{{"apply", 1}, {"apply", 0}, {"check", 1}, {"apply", 0}} {
		command := tc.command
		if tc.downloads == 0 {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
		start := len(fake.Requests())
		if _, _, err := execute(t, "", append(base, "reconcile", command, path)...); err != nil {
			t.Fatal(command, err)
		}
		downloads := 0
		for _, request := range fake.Requests()[start:] {
			if request.Method == "GET" && strings.HasSuffix(request.Path, "/file") {
				downloads++
			}
		}
		if downloads != tc.downloads {
			t.Fatal("original audit was duplicated or skipped", command, downloads)
		}
		if tc.downloads == 0 {
			if err := os.WriteFile(file, []byte("original evidence"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestAllKnownOriginalsAreVerifiedBeforeAnyNewUpload(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	var failSecond atomic.Bool
	var corrupt atomic.Bool
	var uploads atomic.Int32
	failSecond.Store(true)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == "POST" && r.URL.Path == "/api/media/" {
			if uploads.Add(1) == 2 && failSecond.Swap(false) {
				http.Error(w, "fixture rejection before commit", 400)
				return
			}
		}
		if corrupt.Load() && r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/file") {
			testcheck.Check(t).Result(fmt.Fprint(w, "changed server original"))
			return
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "scan.txt")
	if err := os.WriteFile(file, []byte("original evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	input := fmt.Sprintf(`{"operations":[{"type":"media","key":"one","upload":{"file":%q}},{"type":"media","key":"two","upload":{"file":%q}}]}`, file, file)
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err == nil {
		t.Fatal("fixture rejection did not stop apply")
	}
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil || !plan.Uploads[0].Verified || plan.Uploads[1].Sent {
		t.Fatal("rejected upload was marked uncertain or existing upload was lost", err)
	}
	// Keep the first upload unverified to exercise checking a known handle.
	plan.Uploads[0].Verified = false
	// Put the pending new upload first: validating only as each upload is visited
	// would now send it before discovering that the later existing bytes changed.
	plan.Uploads[0], plan.Uploads[1] = plan.Uploads[1], plan.Uploads[0]
	savePlan(t, path, plan)
	corrupt.Store(true)
	start := len(fake.Requests())
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err == nil || !strings.Contains(err.Error(), "original file differs") || uploads.Load() != 2 || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("new upload was sent before checking all existing originals", err, uploads.Load())
	}
	corrupt.Store(false)
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err != nil || uploads.Load() != 3 || len(fake.Records(resource.Media)) != 2 {
		t.Fatal("safe original resume repeated completed uploads", err, uploads.Load())
	}
}
