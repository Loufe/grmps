package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestEarlyFamilyRecoveryPreservesLinksBeforeUnrelatedRecords(t *testing.T) {
	t.Parallel()
	for _, loseFamily := range []bool{true, false} {
		t.Run(fmt.Sprint(loseFamily), func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "people", `{"handle":"child","gramps_id":"I1","parent_family_list":[],"future":{"keep":9007199254740993}}`)
			var familyHandle atomic.Value
			familyHandle.Store("")
			var fail atomic.Bool
			var earlyWrites atomic.Int32
			var seenLinked atomic.Bool
			var unreadable unreadableAfterLoss
			fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if unreadable.refuse(w, r) {
					return
				}
				early := r.Method == "PUT" && r.URL.Path == "/api/families/"+familyHandle.Load().(string)
				if early {
					earlyWrites.Add(1)
				}
				unrelated := r.Method == "POST" && r.URL.Path == "/api/sources/"
				if unrelated {
					links := fake.Record(resource.People, "child")["parent_family_list"].([]any)
					if len(links) != 1 || links[0] != familyHandle.Load().(string) {
						t.Error("unrelated record was sent before ready family links", links)
					}
					seenLinked.Store(true)
				}
				if fail.Load() && (loseFamily && early || !loseFamily && unrelated) && fail.Swap(false) {
					next(httptest.NewRecorder(), r)
					unreadable.lose(r.URL.Path)
					http.Error(w, "committed; acknowledgment lost", 500)
					return
				}
				next(w, r)
			})
			path := filepath.Join(t.TempDir(), "plan.json")
			input := `{"operations":[{"type":"family","key":"lateFamily","family":{"father":"$late"}},{"type":"family","key":"earlyFamily","family":{"father":"$early","children":[{"ref":"I1","frel":"Birth","mrel":"Adopted"}]}},{"type":"person","key":"early","input":{"primary_name":{"first_name":"Early"}}},{"type":"source","key":"unrelated","input":{"title":"Unrelated register"}},{"type":"person","key":"late","input":{"primary_name":{"first_name":"Late"}}}]} `
			if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
				t.Fatal(err)
			}
			before, err := reconcile.Load(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			familyHandle.Store(before.Results["earlyFamily"].Handle)
			fail.Store(true)
			if _, _, err := execute(t, "", append(base, "reconcile", "apply", path, "--batch-size", "1")...); err == nil {
				t.Fatal("lost acknowledgment returned success")
			}
			assertEarlyFamilyCheckpoint(t, fake, path, loseFamily, &earlyWrites)
			checked, err := checkPlan(t, base, path)
			state := "completed"
			if loseFamily {
				state = "applied"
			}
			if err != nil || resource.List(checked["families"])[0].Str("state") != state {
				t.Fatal("early side effects broke resume preflight", checked, err)
			}
			originalChild := fake.Record(resource.People, "child")
			edited, err := resource.Clone(originalChild)
			if err != nil {
				t.Fatal(err)
			}
			edited.Obj("future")["keep"] = "intervening edit"
			fake.Seed(t, "people", edited)
			start := len(fake.Requests())
			if _, _, err := execute(t, "", append(base, "reconcile", "apply", path, "--batch-size", "1")...); err == nil || !strings.Contains(err.Error(), "(field future › keep)") || len(mutations(fake.Requests()[start:])) != 0 {
				t.Fatal("recovery of early memberships concealed an intervening participant edit", err)
			}
			fake.Seed(t, "people", originalChild)
			out, _, err := execute(t, "", append(base, "reconcile", "apply", path, "--batch-size", "1")...)
			assertEarlyFamilyResult(t, fake, out, err, &earlyWrites, &seenLinked)
			child := fake.Record(resource.People, "child")
			refs := resource.List(fake.Record(resource.Families, familyHandle.Load().(string))["child_ref_list"])
			if child.Obj("future").Str("keep") != "9007199254740993" || refs[0].Str("mrel") != "Adopted" {
				t.Fatal("early family discarded unrelated fields or relationship evidence", child, refs)
			}
			if _, err := checkPlan(t, base, path); err != nil {
				t.Fatal("finished early plan failed audit", err)
			}
		})
	}
}

func assertEarlyFamilyCheckpoint(t *testing.T, fake *grampsfake.Server, path string, loseFamily bool, earlyWrites *atomic.Int32) {
	t.Helper()
	pending, err := reconcile.Load(t.Context(), path)
	expectedFamilies := 1
	if loseFamily {
		expectedFamilies = 0
	}
	if err != nil || pending.FamiliesCompleted != expectedFamilies || pending.Completed >= len(pending.Steps) || len(fake.Record(resource.People, "child")["parent_family_list"].([]any)) != 1 || earlyWrites.Load() != 1 {
		t.Fatal("early family failed to grow the tree before later records", pending.Completed, pending.FamiliesCompleted, err)
	}
}

func assertEarlyFamilyResult(t *testing.T, fake *grampsfake.Server, out string, err error, earlyWrites *atomic.Int32, seenLinked *atomic.Bool) {
	t.Helper()
	if err != nil || !strings.Contains(out, `"families_completed":2`) || earlyWrites.Load() != 1 || !seenLinked.Load() || len(fake.Records(resource.Sources)) != 1 || len(fake.Records(resource.Families)) != 2 || len(fake.Records(resource.People)) != 3 {
		t.Fatal("early recovery duplicated writes or lost a pending family", out, err)
	}
}
