package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
)

func TestNameGroupCatalogGuardReadbackNoOpAndUncertainDispatch(t *testing.T) {
	fixture := &nameGroupServer{t: t, catalog: []resource.Object{{"surname": "Synthetic", "group": "Old", "future": json.Number("9223372036854775807")}, {"surname": "Other", "group": "Retained"}}}
	server := httptest.NewServer(fixture)
	defer server.Close()
	client, writer, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "opaque"}}})
	runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
	options := NameGroupOptions{Surname: "Synthetic", Group: "New", DryRun: true}
	preview, err := NameGroup(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	plan := mustPrepareNameGroup(t, client, "New")
	fixture.mu.Lock()
	fixture.catalog[1]["group"] = "Changed elsewhere"
	fixture.mu.Unlock()
	options.DryRun, options.Expect = false, writetest.Document(t, preview.Value).Str("review_hash")
	if _, err := NameGroup(t.Context(), runtime, options); err == nil {
		t.Fatal("runtime accepted a stale surname-group review")
	}
	if _, err := applyReviewed(t, nameGroupWrite(plan.Surname, plan.Group), writer, plan); err == nil {
		t.Fatal("stale catalog was accepted")
	}
	fixture.mu.Lock()
	if fixture.writes != 0 {
		t.Fatal("stale review dispatched")
	}
	fixture.mu.Unlock()
	result, err := NameGroup(t.Context(), runtime, NameGroupOptions{Surname: "Synthetic", Group: "New"})
	if value, _ := result.Value.(nameGroupValue); err != nil || !result.Outcome.Verified || value.Before.Str("group") != "Old" {
		t.Fatal("unreviewed mapping was not verified or lost its previous group", result, err)
	}
	fixture.mu.Lock()
	if fixture.catalog[0].Str("future") != "9223372036854775807" || fixture.catalog[1].Str("group") != "Changed elsewhere" {
		t.Fatal("mapping overwrote unrelated data")
	}
	fixture.mu.Unlock()
	plan = mustPrepareNameGroup(t, client, "New")
	result, err = applyReviewed(t, nameGroupWrite(plan.Surname, plan.Group), writer, plan)
	if err != nil || result.Outcome.Outcome != "unchanged" || !result.Outcome.Verified {
		t.Fatal("mapping no-op failed", result, err)
	}
	options.Expect, err = plan.ReviewHash()
	if err != nil {
		t.Fatal(err)
	}
	result, err = NameGroup(t.Context(), runtime, options)
	if err != nil || result.Outcome.Outcome != "unchanged" || !result.Outcome.Verified {
		t.Fatal("runtime failed to verify an unchanged surname group", result, err)
	}
	fixture.mu.Lock()
	fixture.fail = true
	fixture.mu.Unlock()
	plan = mustPrepareNameGroup(t, client, "Again")
	_, err = applyReviewed(t, nameGroupWrite(plan.Surname, plan.Group), writer, plan)
	var failure *write.OutcomeError
	if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || len(failure.Result.Recovery) == 0 {
		t.Fatal("uncertain mapping lost recovery", err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.writes != 2 {
		t.Fatal("uncertain write retried or no-op dispatched", fixture.writes)
	}
}

func TestNameSettingsWorkflowPreservesEvidenceAndReviewsTheFormatCatalog(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Primary","display_as":0,"group_as":"Old","future":9223372036854775807,"citation_list":["c"],"private":true},"alternate_names":[{"first_name":"Alternate","display_as":0,"future":{"keep":true},"note_list":["n"]}],"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1}`)
	var catalog atomic.Value
	catalog.Store(`[{"number":-1,"name":"Custom","format":"%f","active":true,"future":9223372036854775807}]`)
	fake.Override("GET /api/name-formats/{$}", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(w.Write([]byte(catalog.Load().(string))))
	})
	writer := fake.Writer()
	runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
	format, group := -1, "New"
	options := NameSettingsOptions{Ref: "handle:p", Settings: endpoint.NameSettings{Selector: "0", Format: &format, Group: &group}}
	result, err := NameSettings(t.Context(), runtime, options)
	if err != nil || !result.Outcome.Verified {
		t.Fatal("name settings failed verification", result, err)
	}
	stored := fake.Record(resource.People, "p")
	alternate := resource.List(stored["alternate_names"])[0]
	if stored.Obj("primary_name").Str("group_as") != "Old" || stored.Obj("primary_name").Str("future") != "9223372036854775807" || alternate.Str("display_as") != "-1" || alternate.Str("group_as") != "New" || alternate.Obj("future")["keep"] != true || len(alternate["note_list"].([]any)) != 1 {
		t.Fatal("name settings changed unrelated evidence", stored)
	}
	options.Settings.Selector, options.DryRun = "primary", true
	preview, err := NameSettings(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Store(`[{"number":-1,"name":"Custom","format":"%l","active":true,"future":9223372036854775807}]`)
	options.DryRun, options.Expect = false, writetest.Document(t, preview.Preview).Str("review_hash")
	start := len(fake.Requests())
	if _, err := NameSettings(t.Context(), runtime, options); err == nil {
		t.Fatal("changed native name format did not invalidate the review")
	}
	for _, request := range fake.Requests()[start:] {
		if request.Method != "GET" {
			t.Fatal("stale format catalog caused a mutation", request)
		}
	}
}

type nameGroupServer struct {
	t       *testing.T
	mu      sync.Mutex
	catalog []resource.Object
	writes  int
	fail    bool
}

func (f *nameGroupServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/users/-/":
		writeSettingsText(f.t, w, `{"tree":"one"}`)
	case "/api/name-groups/":
		writeSettingsJSON(f.t, w, f.catalog)
	case "/api/name-groups/Synthetic":
		writeSettingsText(f.t, w, fmt.Sprintf(`{"surname":"Synthetic","group":%q}`, f.catalog[0].Str("group")))
	case "/api/name-groups/Synthetic/New", "/api/name-groups/Synthetic/Again":
		if r.Method != http.MethodPost {
			f.t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		f.writes++
		if r.URL.Path == "/api/name-groups/Synthetic/New" {
			f.catalog[0]["group"] = "New"
		} else {
			f.catalog[0]["group"] = "Again"
		}
		if f.fail {
			w.WriteHeader(http.StatusInternalServerError)
		} else {
			w.WriteHeader(http.StatusCreated)
			writeSettingsText(f.t, w, `{}`)
		}
	default:
		f.t.Errorf("unexpected endpoint %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func mustPrepareNameGroup(t *testing.T, client *gramps.Client, group string) NameGroupPlan {
	t.Helper()
	plan, err := prepareNameGroup(t.Context(), client, "Synthetic", group)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}
