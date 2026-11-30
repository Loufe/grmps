package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestAPIRecordReplacementChecksFullStoredRecord(t *testing.T) {
	t.Parallel()
	const stored = `{"handle":"h1","gramps_id":"I1","gender":2,"primary_name":{"first_name":"Ada","surname_list":[],"citation_list":["c1"]},"note_list":["n1"],"future":9007199254740993,"change":1,"profile":{"name":"Ada"}}`
	const complete = `{"handle":"h1","gramps_id":"I1","gender":0,"primary_name":{"first_name":"Ada","surname_list":[],"citation_list":["c1"]},"note_list":[],"future":9007199254740993}`
	cases := []struct {
		name, path, body, missing string
		noAuth                    bool
	}{
		{"handle only", "people/h1", `{"handle":"h1"}`, "future", false},
		{"nested partial", "people/h1", strings.ReplaceAll(complete, `,"citation_list":["c1"]`, ""), "primary_name.citation_list", false},
		{"missing unknown field", "people/h1", strings.ReplaceAll(complete, `,"future":9007199254740993`, ""), "future", false},
		{"null name", "people/h1", strings.ReplaceAll(complete, `{"first_name":"Ada","surname_list":[],"citation_list":["c1"]}`, "null"), "primary_name", false},
		{"complete", "people/h1", complete, "", false},
		{"encoded endpoint", "/%61pi/%70eople/h1", `{"handle":"h1"}`, "future", false},
		{"public replacement", "people/h1", complete, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", "token")
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveServerVersion(t, w, r) {
					return
				}
				requests = append(requests, r.Method)
				if r.URL.Path != "/api/people/h1" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				if tc.noAuth && r.Header.Get("Authorization") != "" {
					t.Error("public validation sent credentials")
				}
				if r.Method == "GET" {
					if r.URL.RawQuery != "" {
						t.Errorf("validation must read a full record, got query %s", r.URL.RawQuery)
					}
					testcheck.Check(t).Result(fmt.Fprint(w, stored))
					return
				}
				body, _ := io.ReadAll(r.Body)
				if string(body) != tc.body {
					t.Errorf("request body changed: %s", body)
				}
				testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
			}))
			defer srv.Close()
			args := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "api", "PUT", tc.path, "--data", tc.body, "-q", "keys=handle"}
			if tc.noAuth {
				args = append(args, "--no-auth")
			}
			_, _, err := execute(t, "", args...)
			if tc.missing != "" {
				if err == nil || !strings.Contains(err.Error(), "missing field "+tc.missing) || fmt.Sprint(requests) != "[GET]" {
					t.Fatalf("partial replacement was not blocked: error=%v, requests=%v", err, requests)
				}
			} else if err != nil || fmt.Sprint(requests) != "[GET PUT]" {
				t.Fatalf("complete replacement failed: error=%v, requests=%v", err, requests)
			}
		})
	}
}

func TestAPIReplacementReadFailureNeverWrites(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		requests++
		if r.Method != "GET" {
			t.Error("PUT sent after failed validation read")
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	_, _, err := execute(t, "", "--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "api", "PUT", "people/h1", "--data", `{"handle":"h1"}`)
	if err == nil || !strings.Contains(err.Error(), "no PUT was sent") || requests != 1 {
		t.Fatalf("error=%v, requests=%d", err, requests)
	}
}

func TestAPIReplacementRefusesOutputOverwriteBeforeValidationRead(t *testing.T) {
	t.Parallel()
	srv, base := recordServer(t)
	dir := t.TempDir()
	output := filepath.Join(dir, "response.json")
	if err := os.WriteFile(output, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := execute(t, "", append(base, "api", "PUT", "people/h1", "--data", `{"handle":"h1"}`, "--output", output)...)
	if err == nil || len(srv.Requests()) != 0 {
		t.Fatalf("output overwrite was not refused before requests: err=%v, requests=%d", err, len(srv.Requests()))
	}
}
