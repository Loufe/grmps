package resource_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestResolveIDsUsesBoundedQueriesAndFullPlanningOriginals(t *testing.T) {
	fake := grampsfake.New(t)
	refs := []string{}
	for i := range 130 {
		id := fmt.Sprintf("S%d", i)
		fake.Seed(t, "sources", resource.Object{"handle": fmt.Sprintf("source-%d", i), "gramps_id": id, "title": "Complete record", "future": resource.Object{"keep": "original"}})
		refs = append(refs, "id:"+id)
	}
	refs = append(refs, refs[0])
	lookup := resource.NewPlanningLookup(fake.Client())
	if err := lookup.Resolve(t.Context(), resource.Sources, refs); err != nil {
		t.Fatal(err)
	}
	originals, err := lookup.Originals()
	if err != nil || len(originals) != 130 || originals[0].Record.Obj("future").Str("keep") != "original" {
		t.Fatal("query rows became incomplete planning snapshots", originals, err)
	}
	if len(fake.Requests()) != 6 {
		t.Fatal("expected three identity queries and three full batches", fake.Requests())
	}
	for _, request := range fake.Requests() {
		if request.Method == "POST" {
			query, err := resource.DecodeQuery(request.Body)
			if ids, _ := query.Env["IDS"].([]any); err != nil || query.Count || len(ids) == 0 || len(ids) > 64 {
				t.Fatal("unbounded or counted identity query", query, err)
			}
		} else if request.Query.Get("keys") != "" || !request.Query.Has("handles") {
			t.Fatal("identity did not lead to a full native batch", request)
		}
	}
	for _, ref := range refs {
		if record, err := lookup.Find(t.Context(), resource.Sources, ref); err != nil || record.Str("title") != "Complete record" {
			t.Fatal(ref, record, err)
		}
	}
	if len(fake.Requests()) != 6 {
		t.Fatal("duplicate references bypassed the invocation cache")
	}
}

func TestResolveIDQueriesPreserveNamespacesFallbackAndErrors(t *testing.T) {
	for _, scenario := range []string{"collision", "fallback", "strict missing", "automatic missing", "ambiguous", "small"} {
		t.Run(scenario, func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "sources", `{"handle":"shared","gramps_id":"S0","title":"Handle owner"}`)
			fake.SeedJSON(t, "sources", `{"handle":"other","gramps_id":"shared","title":"ID owner"}`)
			fake.SeedJSON(t, "sources", `{"handle":"fallback","gramps_id":"S2","title":"Fallback owner"}`)
			refs := []string{"handle:shared", "shared", "id:S2", "id:S0", "id:shared"}
			switch scenario {
			case "fallback":
				refs[1] = "fallback"
			case "strict missing":
				refs[1] = "id:fallback"
			case "automatic missing":
				refs[1] = "absent"
			case "ambiguous":
				fake.SeedJSON(t, "sources", `{"handle":"duplicate","gramps_id":"shared"}`)
			case "small":
				refs = []string{"id:S0", "id:S2", "id:S0"}
			}
			lookup := resource.NewLookup(fake.Client())
			err := lookup.Resolve(t.Context(), resource.Sources, refs)
			switch scenario {
			case "strict missing", "automatic missing":
				if !resource.IsNotFound(err) {
					t.Fatal("missing identifier lost its error category", err)
				}
				return
			case "ambiguous":
				var domain *fault.Error
				if !errors.As(err, &domain) || domain.Code != fault.AmbiguousCode {
					t.Fatal("duplicate ID was accepted", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			queries := 0
			for _, request := range fake.Requests() {
				if request.Method == "POST" {
					queries++
				}
			}
			if scenario == "small" && queries != 0 || scenario != "small" && queries != 1 {
				t.Fatal("wrong small-selection strategy", queries)
			}
			if scenario == "small" {
				return
			}
			for _, ref := range refs {
				record, err := lookup.Find(t.Context(), resource.Sources, ref)
				want := "ID owner"
				switch ref {
				case "handle:shared", "id:S0":
					want = "Handle owner"
				case "fallback", "id:S2":
					want = "Fallback owner"
				}
				if err != nil || record.Str("title") != want {
					t.Fatal("namespace or fallback confused owners", ref, record, err)
				}
			}
		})
	}
}

func TestResolveIDQueriesRejectUntrustedIdentitiesAndChangedIDs(t *testing.T) {
	for _, rows := range []string{`[{"handle":"h","gramps_id":"unrequested"}]`, `[{"gramps_id":"S1"}]`, `[{"handle":"h","gramps_id":1}]`, `[{"handle":"h","gramps_id":"S1"},{"handle":"h","gramps_id":"S2"}]`, `[{"handle":"h","gramps_id":"S1"}]`} {
		fake := grampsfake.New(t)
		fake.SeedJSON(t, "sources", `{"handle":"h","gramps_id":"changed","title":"Keep"}`)
		fake.Override("POST /api/sources/query/", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"items":%s,"next_after":null}`, rows))
		})
		client := fake.Client()
		err := resource.NewLookup(client).Resolve(t.Context(), resource.Sources, []string{"S1", "S2", "S3"})
		if err == nil {
			t.Fatal("untrusted identity query accepted", rows)
		}
	}
}
