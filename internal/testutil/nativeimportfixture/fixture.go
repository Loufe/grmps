// Package nativeimportfixture provides the synthetic native restore/sync server shared by CLI and runtime tests.
package nativeimportfixture

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

// Fixture simulates one native job and one person. Hold Mu when changing or reading its job/tree state.
type Fixture struct {
	URL, File, Token   string
	Mu                 sync.Mutex
	State              string
	Reject, Dispatches int
	Changed, Restored  bool
	syncPayload        []resource.Object
}

// New starts a pending native job fixture and creates its synthetic restore file.
func New(t *testing.T) *Fixture {
	t.Helper()
	fixture := &Fixture{State: "PENDING"}
	summary := func(zero bool) resource.Object {
		result := resource.Object{}
		for _, action := range []string{"to_add", "to_update", "to_delete", "unchanged"} {
			counts := map[string]any{}
			for _, kind := range resource.Types {
				counts[kind.Name] = 0
			}
			if action == "to_update" && !zero {
				counts["people"] = 1
			}
			if action == "unchanged" && zero {
				counts["people"] = 1
			}
			result[action] = counts
		}
		return result
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.Mu.Lock()
		defer fixture.Mu.Unlock()
		switch r.URL.Path {
		case "/api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","role":4,"tree":"one"}`))
		case "/api/trees/-":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"id":"one"}`))
		case "/api/transactions/history/":
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"id":9007199254740993}]`))
		case "/api/transactions/history/objects/Person/person":
			value := "changed"
			if fixture.Restored {
				value = "original"
			}
			var state resource.Object
			testcheck.Check(t).Error(jsoninput.Decode([]byte(fmt.Sprintf(`{"_class":"Person","handle":"person","gramps_id":"I0001","change":1,"primary_name":{"_class":"Name","first_name":%q},"future":{"exact":9007199254740993}}`, value)), &state))
			if fixture.Restored && len(fixture.syncPayload) > 0 {
				state = fixture.syncPayload[len(fixture.syncPayload)-1].Obj("new")
			}
			testcheck.Check(t).Error(json.NewEncoder(w).Encode([]resource.Object{{"new_data": map[string]any(state)}}))
		case "/api/transactions/":
			fixture.Dispatches++
			if r.URL.Query().Get("force") != "false" || r.URL.Query().Get("background") != "true" {
				t.Error("native desktop conflict/background protocol lost", r.URL)
			}
			decoder := json.NewDecoder(r.Body)
			decoder.UseNumber()
			if err := decoder.Decode(&fixture.syncPayload); err != nil {
				t.Error(err)
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"job-one"}}`))
		case "/api/importers/gramps/file/restore":
			if r.URL.Query().Get("dry_run") == "true" {
				testcheck.Check(t).Error(json.NewEncoder(w).Encode(summary(fixture.Restored)))
				return
			}
			fixture.Dispatches++
			if fixture.Reject != 0 {
				w.WriteHeader(fixture.Reject)
				testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"rejected"}`))
				return
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"job-one"}}`))
		case "/api/tasks/job-one":
			if fixture.State == "SUCCESS" {
				fixture.Restored = true
			}
			testcheck.Check(t).Error(json.NewEncoder(w).Encode(resource.Object{"task_id": "job-one", "state": fixture.State, "result_object": summary(false)}))
		case "/api/people/":
			w.Header().Set("X-Total-Count", "1")
			value := "changed"
			if fixture.Changed {
				value = "stale"
			}
			if fixture.Restored {
				value = "original"
			}
			testcheck.Check(t).Result(fmt.Fprintf(w, `[{"handle":"person","gramps_id":"I0001","change":1,"primary_name":{"first_name":%q},"future":{"exact":9007199254740993}}]`, value))
		default:
			if strings.HasSuffix(r.URL.Path, "/") && r.Method == "GET" {
				w.Header().Set("X-Total-Count", "0")
				testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
				return
			}
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	fixture.URL = server.URL
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":["ImportFile","ViewPrivate","BatchDeleteObjects","AddObject","EditObject","DeleteObject"]}`))
	fixture.Token = "header." + claims + ".signature"
	fixture.File = filepath.Join(t.TempDir(), "tree.gramps")
	if err := os.WriteFile(fixture.File, []byte("Synthetic backup bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	return fixture
}
