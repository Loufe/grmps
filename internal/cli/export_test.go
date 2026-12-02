package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestExportTypedFiltersAndUnsupportedOptions(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	var posts atomic.Int32
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/exporters/ged7":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"extension":"ged7","name":"GEDCOM 7"}`))
		case "GET /api/people/p":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"p","gramps_id":"I123"}`))
		case "POST /api/exporters/ged7/file":
			posts.Add(1)
			query := r.URL.Query()
			if query.Has("unknown") {
				w.WriteHeader(http.StatusUnprocessableEntity)
				testcheck.Check(t).Result(fmt.Fprint(w, `{"error":{"code":422,"message":"unknown: Unknown field."}}`))
				return
			}
			if query.Get("person") != "Ancestors" || query.Get("gramps_id") != "I123" || query.Get("private") != "true" || query.Get("include_media") != "false" || query.Get("current_year") != "2020" || query.Get("living") != "ExcludeAll" {
				t.Error("export filters changed", query)
			}
			if query.Has("include_children") || query.Has("compress") {
				t.Error("unsupplied flags replaced native defaults", query)
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"export-job"}}`))
		default:
			t.Errorf("unexpected export request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "session"), "export", "generate", "ged7"}
	out, _, err := execute(t, "", append(append([]string{}, base...), "--options", `{"private":false,"living":"ExcludeAll"}`, "--person-filter", "Ancestors", "--for-person", "handle:p", "--exclude-private", "--include-media=false", "--current-year", "2020")...)
	if err != nil || posts.Load() != 1 || !strings.Contains(out, `"job_id":"export-job"`) {
		t.Fatal(out, err, posts.Load())
	}
	for _, options := range []string{`{"jwt":"secret"}`, `{"sequence":"privacy,missing"}`, `{"person":"Ancestors"}`, `{"gramps_id":"I123"}`} {
		if _, _, err := execute(t, "", append(append([]string{}, base...), "--options", options)...); err == nil || posts.Load() != 1 {
			t.Fatal("invalid export dispatched work", options, err, posts.Load())
		}
	}
	if _, _, err := execute(t, "", append(append([]string{}, base...), "--options", `{"unknown":true}`)...); ExitCode(err) != ExitUsage || posts.Load() != 2 {
		t.Fatal("server option rejection lost its input category", err, posts.Load())
	}
	options, _, err := execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "session"), "export", "options", "ged7")
	if err != nil || !strings.Contains(options, `"name":"include_children"`) || strings.Contains(options, `"name":"jwt"`) {
		t.Fatal("option discovery incomplete", options, err)
	}
}
