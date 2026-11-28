package contract_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestEarlyFamilyRecoveryContract(t *testing.T) {
	requireContract(t)
	original := startServer(t)
	root := original.written(t, "", "people", "create", "--given", "Child")
	target, _ := url.Parse(original.base[1])
	reverse := httputil.NewSingleHostReverseProxy(target)
	responses := new(earlyFamilyResponses)
	responses.handle.Store("")
	responses.loseFamily.Store(true)
	proxy := httptest.NewServer(responses.handler(t, reverse, original, root.Str("handle")))
	defer proxy.Close()
	s := original
	s.base = slices.Clone(original.base)
	s.base[1] = proxy.URL
	cfg, err := config.Load(t.Context(), s.base[3])
	if err != nil {
		t.Fatal(err)
	}
	cfg.URL = proxy.URL + "/api/"
	if err := config.Save(s.base[3], cfg); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	input := fmt.Sprintf(`{"operations":[{"type":"family","key":"lateFamily","family":{"father":"$late","children":[{"ref":"$early"}]}},{"type":"family","key":"earlyFamily","family":{"father":"$early","children":[{"ref":%q,"frel":"Birth","mrel":"Adopted"}]}},{"type":"person","key":"early","input":{"primary_name":{"first_name":"Parent"}}},{"type":"source","key":"unrelated","input":{"title":"Unrelated evidence"}},{"type":"person","key":"late","input":{"primary_name":{"first_name":"Grandparent"}}}]}`, root.Str("handle"))
	s.command(t, input, "reconcile", "prepare", "--input", "@-", "--output", path)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := reconcile.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	responses.handle.Store(planned.Results["earlyFamily"].Handle)
	preview := s.command(t, "", "reconcile", "apply", path, "--batch-size", "2", "--dry-run")
	schedule := resource.List(preview["family_schedule"])
	if preview.Obj("batching").Str("create_batches") != "3" || len(schedule) != 2 || schedule[0].Str("after_record_step") != "3" || schedule[1].Str("after_record_step") != "5" {
		t.Fatal("dry run did not predict early family boundaries", preview)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("family scheduling preview changed saved progress", err)
	}
	// Both acknowledgments are lost after commit; one read of each target establishes the stored write and apply continues.
	responses.loseBatch.Store(true)
	result := s.written(t, "", "reconcile", "apply", path, "--batch-size", "2")
	if responses.loseFamily.Load() || responses.loseBatch.Load() || result.Str("families_completed") != "2" || result.Str("completed") != "5" || responses.batches.Load() != 3 || responses.familyWrites.Load() != 1 {
		t.Fatal("lost acknowledgments were not resolved without repeating writes", result)
	}
	child := original.stored(t, resource.People, root.Str("handle"))
	refs := resource.List(original.stored(t, resource.Families, responses.handle.Load().(string))["child_ref_list"])
	if !slices.Contains(child["parent_family_list"].([]any), any(responses.handle.Load().(string))) || refs[0].Str("mrel") != "Adopted" {
		t.Fatal("native reciprocal links or child metadata were lost", child, refs)
	}
	s.command(t, "", "reconcile", "check", path)
	rules := fmt.Sprintf(`{"function":"and","rules":[{"name":"IsAncestorOf","values":[%q,"0"]}]}`, root.Str("gramps_id"))
	ancestors := s.command(t, "", "people", "list", "--filter-rules", rules, "--all", "--keys", "handle,gramps_id")
	if ancestors.Str("count") != "2" {
		t.Fatal("native ancestor tree did not grow", ancestors)
	}
}

type earlyFamilyResponses struct {
	handle                         atomic.Value
	written, loseFamily, loseBatch atomic.Bool
	familyWrites, batches          atomic.Int32
}

func (responses *earlyFamilyResponses) handler(t *testing.T, reverse *httputil.ReverseProxy, original session, root string) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		early := r.Method == "PUT" && r.URL.Path == "/api/families/"+responses.handle.Load().(string)
		if early {
			responses.familyWrites.Add(1)
		}
		batch := r.Method == "POST" && r.URL.Path == "/api/objects/"
		if batch {
			responses.batches.Add(1)
		}
		if batch && responses.written.Load() {
			person, err := resource.Stored(r.Context(), original.client, resource.People, root)
			links, _ := person["parent_family_list"].([]any)
			if err != nil || !slices.Contains(links, any(responses.handle.Load().(string))) {
				t.Errorf("unrelated batch preceded native family links: %v", err)
			}
		}
		if early && responses.loseFamily.Swap(false) || batch && responses.written.Load() && responses.loseBatch.Swap(false) {
			recorder := httptest.NewRecorder()
			reverse.ServeHTTP(recorder, r)
			if recorder.Code != http.StatusOK && recorder.Code != http.StatusCreated {
				t.Errorf("native write failed before injected response loss: %d %s", recorder.Code, recorder.Body.String())
			}
			if early {
				responses.written.Store(true)
			}
			http.Error(w, "native write committed; acknowledgment lost", 500)
			return
		}
		reverse.ServeHTTP(w, r)
		if early {
			responses.written.Store(true)
		}
	})
}
