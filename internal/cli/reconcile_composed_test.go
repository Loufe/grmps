package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestComposedFamilyCreatesRecordsAndVerifiesReciprocalLinks(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"child","gramps_id":"I1","primary_name":{"first_name":"Child"},"parent_family_list":[],"future":"keep"}`)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"family","key":"family","family":{"father":"$parent","children":[{"ref":"I1","frel":"Birth","mrel":"Adopted"}]}},{"type":"person","key":"parent","input":{"primary_name":{"first_name":"Parent"}}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Families) != 1 {
		t.Fatal(plan, err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err != nil {
		t.Fatal(err)
	}
	family := fake.Record(resource.Families, plan.Results["family"].Handle)
	parent := fake.Record(resource.People, plan.Results["parent"].Handle)
	child := fake.Record(resource.People, "child")
	if family.Str("father_handle") != parent.Str("handle") || resource.List(family["child_ref_list"])[0].Str("mrel") != "Adopted" || len(parent["family_list"].([]any)) != 1 || len(child["parent_family_list"].([]any)) != 1 || child.Str("future") != "keep" {
		t.Fatal(family, parent, child)
	}
	start := len(fake.Requests())
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err != nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("resume wrote", err)
	}
	if _, err := checkPlan(t, base, file); err != nil {
		t.Fatal(err)
	}
	child["another_unknown"] = "external edit"
	fake.Seed(t, "people", child)
	if _, err := checkPlan(t, base, file); err == nil {
		t.Fatal("completed family masked an external edit")
	}
}

func TestComposedFamilyRecoversLostTypedWriteWithoutDuplication(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","family_list":[]}`)
	var fail atomic.Bool
	var unreadable unreadableAfterLoss
	fail.Store(true)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if unreadable.refuse(w, r) {
			return
		}
		if r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/families/") && fail.Swap(false) {
			next(httptest.NewRecorder(), r)
			unreadable.lose(r.URL.Path)
			http.Error(w, "lost after commit", 500)
			return
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"family","key":"f","family":{"father":"I1"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err == nil {
		t.Fatal("lost response accepted")
	}
	start := len(fake.Requests())
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err != nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("family recovery rewrote", err)
	}
}

func TestSavedUploadRejectsSuppliedHandle(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"media","input":{"handle":"new-media"},"upload":{"file":"scan.jpg"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err == nil || !strings.Contains(err.Error(), "handle") || len(fake.Requests()) != 0 {
		t.Fatal("expected a local error for a caller-supplied placeholder", err)
	}
}

func TestComposedMediaVerifiesOriginalAndPreservesCitationCrop(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1","media_list":[],"future":"keep"}`)
	file := filepath.Join(t.TempDir(), "scan.txt")
	if err := os.WriteFile(file, []byte("original scan"), 0600); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(t.TempDir(), "plan.json")
	input := fmt.Sprintf(`{"operations":[{"type":"media","key":"scan","input":{"desc":"Register page"},"upload":{"file":%q},"media_links":[{"to":"citation:C1","input":{"rect":[10,20,90,80]}}]}]}`, file)
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", planPath)...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", planPath)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), planPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.Records(resource.Media)) != 1 || fake.Records(resource.Media)[0].Str("desc") != "Register page" || plan.Results["scan"].Handle != fake.Records(resource.Media)[0].Str("handle") {
		t.Fatal("upload handle/metadata lost")
	}
	link := resource.List(fake.Record(resource.Citations, "c")["media_list"])[0]
	if link.Str("ref") != plan.Results["scan"].Handle || len(link["rect"].([]any)) != 4 {
		t.Fatal("crop/ownership lost", link)
	}
	start := len(fake.Requests())
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", planPath)...); err != nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("media resume wrote", err)
	}
	if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := checkPlan(t, base, planPath); err == nil {
		t.Fatal("changed original accepted")
	}
}

func TestComposedMediaDoesNotRepeatUncertainUploads(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	var fail atomic.Bool
	fail.Store(true)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == "POST" && r.URL.Path == "/api/media/" && fail.Swap(false) {
			next(httptest.NewRecorder(), r)
			http.Error(w, "lost after commit", 500)
			return
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "scan.txt")
	testcheck.Require(t).Error(os.WriteFile(file, []byte("original"), 0600))
	path := filepath.Join(t.TempDir(), "plan.json")
	input := fmt.Sprintf(`{"operations":[{"type":"media","key":"scan","input":{"desc":"Scan"},"upload":{"file":%q}}]}`, file)
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err == nil {
		t.Fatal("lost upload response accepted")
	}
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	start := len(fake.Requests())
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err == nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("uncertain upload repeated", err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "recover-media", path, plan.Uploads[0].Placeholder, fake.Records(resource.Media)[0].Str("handle"))...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err != nil || len(fake.Records(resource.Media)) != 1 {
		t.Fatal("explicit recovery failed", err)
	}
}

func TestComposedMediaResumesAfterRejectedReadback(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	var fail atomic.Bool
	var uploaded atomic.Bool
	fail.Store(true)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/media/" {
			uploaded.Store(true)
		}
		if uploaded.Load() && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/media/") && fail.Swap(false) {
			http.Error(w, "readback denied after upload", http.StatusForbidden)
			return
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "scan.txt")
	if err := os.WriteFile(file, []byte("original scan"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	input := fmt.Sprintf(`{"operations":[{"type":"media","key":"scan","input":{"desc":"Register page"},"upload":{"file":%q}}]}`, file)
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err == nil {
		t.Fatal("failed readback accepted")
	}
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil {
		t.Fatal("upload progress cannot be loaded", err)
	}
	upload := plan.Uploads[0]
	if !upload.Sent || upload.Handle == "" || upload.Verified || upload.Original != nil {
		t.Fatalf("upload identity lost after failed readback: %+v", upload)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err != nil {
		t.Fatal("known upload could not resume", err)
	}
	plan, err = reconcile.Load(t.Context(), path)
	if err != nil || !plan.Uploads[0].Verified || plan.Results["scan"].Handle != upload.Handle {
		t.Fatal("resumed upload did not retain its identity", plan.Uploads, err)
	}
	posts := 0
	for _, request := range fake.Requests() {
		if request.Method == http.MethodPost && request.Path == "/api/media/" {
			posts++
		}
	}
	if posts != 1 || len(fake.Records(resource.Media)) != 1 || fake.Record(resource.Media, upload.Handle).Str("desc") != "Register page" {
		t.Fatal("resume repeated the upload or lost metadata", posts, fake.Records(resource.Media))
	}
}

func TestComposedUploadsValidateAllBeforeSendingAndRetainSnapshots(t *testing.T) {
	t.Parallel()
	for _, changedBefore := range []bool{true, false} {
		t.Run(fmt.Sprint(changedBefore), func(t *testing.T) {
			fake, base := recordServer(t)
			files := []string{filepath.Join(t.TempDir(), "one.txt"), filepath.Join(t.TempDir(), "two.txt")}
			for _, file := range files {
				if err := os.WriteFile(file, []byte("checked"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			uploads := 0
			fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if r.Method == "POST" && r.URL.Path == "/api/media/" {
					uploads++
					if uploads == 1 && !changedBefore {
						if err := os.WriteFile(files[1], []byte("changed"), 0600); err != nil {
							t.Error(err)
						}
					}
				}
				next(w, r)
			})
			planPath := filepath.Join(t.TempDir(), "plan.json")
			input := fmt.Sprintf(`{"operations":[{"type":"media","key":"one","upload":{"file":%q}},{"type":"media","key":"two","upload":{"file":%q}}]}`, files[0], files[1])
			if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", planPath)...); err != nil {
				t.Fatal(err)
			}
			if changedBefore {
				if err := os.WriteFile(files[1], []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, _, err := execute(t, "", append(base, "reconcile", "apply", planPath)...)
			if changedBefore {
				if err == nil || uploads != 0 {
					t.Fatal("wrote before checking every original", err, uploads)
				}
			} else if err != nil || uploads != 2 || len(fake.Records(resource.Media)) != 2 {
				t.Fatal("later source change altered checked snapshot", err, uploads)
			}
		})
	}
}
