package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestAPIQueryReadsDuringWriteAndRetainsReadResults(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	requests := 0
	response := `{"items":[{"handle":"p","gramps_id":"I1"}],"next_after":null}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		requests++
		if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/query/") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		testcheck.Check(t).Result(fmt.Fprint(w, response))
	}))
	t.Cleanup(server.Close)
	configPath := filepath.Join(t.TempDir(), "session.json")
	base := []string{"--url", server.URL, "--config", configPath, "--lock-timeout", "0"}
	release, err := lock.Write(t.Context(), testSharedWriteLockPath(t), lock.Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, kind := range resource.Types {
		args := append(slices.Clone(base), "api", "post", "/api/"+kind.Name+"/query/", "--data", `{"limit":1}`)
		out, diagnostic, err := execute(t, "", args...)
		if err != nil || strings.TrimSpace(out) != response || diagnostic != "" {
			t.Fatal("read query took a write lock or returned a write receipt", kind.Name, out, diagnostic, err)
		}
	}
	destination := filepath.Join(t.TempDir(), "query.json")
	args := append(slices.Clone(base), "api", "POST", "people/query/", "--data", `{}`, "--output", destination)
	out, _, err := execute(t, "", args...)
	data, readErr := os.ReadFile(destination)
	if err != nil || readErr != nil || string(data) != response || strings.Contains(out, "outcome") {
		t.Fatal("query download lost bytes or returned write metadata", out, err, readErr)
	}
	start := requests
	for _, args := range [][]string{
		{"api", "POST", "people/query/", "--data", `{}`, "--result", "diff"},
		{"api", "POST", "people/", "--data", `{}`},
		{"api", "POST", "unknown/query/", "--data", `{}`},
	} {
		if _, _, err := execute(t, "", append(slices.Clone(base), args...)...); err == nil || requests != start {
			t.Fatal("read accepted diff or unknown POST bypassed write lock", args, err)
		}
	}
}

func TestAPIQueryFailureHasNoUncertainMutationReceipt(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		requests++
		w.WriteHeader(http.StatusServiceUnavailable)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"query unavailable"}`))
	}))
	t.Cleanup(server.Close)
	args := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "session.json"), "api", "POST", "people/query/", "--data", `{}`}
	out, _, err := execute(t, "", args...)
	if err == nil || out != "" || requests != 1 || strings.Contains(err.Error(), "may have committed") {
		t.Fatal("read failure was treated as an uncertain mutation", out, requests, err)
	}
}

func TestAPIRejectsMalformedJSONBeforePreview(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, body := range []string{`{"limit":0,"limit":1}`, "{\"future\":\"\xff\"}"} {
		out, _, err := execute(t, "", "--url", "https://example.invalid", "api", "POST", "people/query/", "--no-auth", "--dry-run", "--data", body)
		if err == nil || !strings.Contains(err.Error(), "request body must be valid JSON") || out != "" {
			t.Fatal("malformed JSON reached request preview", out, err)
		}
	}
}

func TestRunAPIReadReturnsExactResponseBytes(t *testing.T) {
	t.Parallel()
	const response = "{\"b\": 1,  \"a\":[]}\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		if r.Method != "GET" || r.URL.Path != "/api/metadata/" || r.URL.Query().Get("locale") != "fr" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		testcheck.Check(t).Result(fmt.Fprint(w, response))
	}))
	t.Cleanup(server.Close)
	client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion})
	if err != nil {
		t.Fatal(err)
	}
	options := apiOptions{method: "GET", path: "metadata/", values: url.Values{"locale": {"fr"}}, noAuth: true}
	result, err := runAPI(t.Context(), client, nil, options)
	if err != nil || !result.exact || string(result.body) != response || result.receipt != nil {
		t.Fatal("read did not return exact response bytes", result, err)
	}
	options.dryRun, options.method = true, "PATCH"
	preview, err := apiPreview(client, options)
	if err != nil || preview.Method != "PATCH" || preview.Authenticated || !strings.HasSuffix(preview.URL, "/api/metadata/?locale=fr") {
		t.Fatal("preview", preview, err)
	}
}
