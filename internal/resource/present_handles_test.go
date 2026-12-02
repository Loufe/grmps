package resource_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestStoredBatchAllowsMissingAndBoundsNativeQueries(t *testing.T) {
	fake := grampsfake.New(t)
	handles := []string{}
	for i := range 130 {
		handles = append(handles, fmt.Sprintf("source-%d", i))
	}
	handles = append(handles, handles[0])
	fake.Seed(t, "sources", resource.Object{"handle": handles[0]}, resource.Object{"handle": handles[129]})
	stored, err := resource.StoredBatch(context.Background(), fake.Client(), resource.Sources, handles, handles, nil)
	if err != nil || len(stored) != 130 || stored[handles[0]] == nil || stored[handles[129]] == nil || stored[handles[1]] != nil {
		t.Fatal(stored, err)
	}
	requests := fake.Requests()
	if len(requests) != 3 {
		t.Fatal("handle checks did not use bounded batches", requests)
	}
	for _, request := range requests {
		if request.Method != "GET" || request.Path != "/api/sources/" || len(strings.Split(request.Query.Get("handles"), ",")) > 64 {
			t.Fatal("unexpected handle check", request)
		}
	}
}

func TestStoredBatchRejectsInvalidInputBeforeRequests(t *testing.T) {
	for _, invalid := range []string{"", ".", "..", "one,two", "path/handle", `path\handle`} {
		fake := grampsfake.New(t)
		if _, err := resource.StoredBatch(t.Context(), fake.Client(), resource.Sources, []string{"valid", invalid}, nil, nil); err == nil || len(fake.Requests()) != 0 {
			t.Fatal("invalid stored handle reached server", invalid, err)
		}
	}
}

func TestStoredBatchRejectsUntrustedBatchResults(t *testing.T) {
	for _, tc := range []struct {
		name, body, total, message string
	}{
		{"unrequested", `[{"handle":"other"}]`, "1", "unrequested"},
		{"repeated", `[{"handle":"a"},{"handle":"a"}]`, "2", "repeated record"},
		{"missing_handle", `[{}]`, "1", "needs a handle"},
		{"null", `[null]`, "1", "null record"},
		{"truncated", `[{"handle":"a"}]`, "2", "ended before"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Total-Count", tc.total)
				body := tc.body
				if r.URL.Query().Get("page") != "1" {
					body = "[]"
				}
				testcheck.Check(t).Result(fmt.Fprint(w, body))
			}))
			defer server.Close()
			client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: grampsfake.Token}}})
			if err != nil {
				t.Fatal(err)
			}
			stored, err := resource.StoredBatch(t.Context(), client, resource.Sources, []string{"a", "b"}, nil, nil)
			if err == nil || stored != nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatal("unsafe stored batch", stored, err)
			}
		})
	}
}

func TestStoredBatchKeepsFullRecordsAndConfirmsMissingHandles(t *testing.T) {
	fake := grampsfake.New(t)
	handles := []string{}
	for i := range 130 {
		handle := fmt.Sprintf("source-%d", i)
		handles = append(handles, handle)
		if i != 65 {
			fake.Seed(t, "sources", resource.Object{"handle": handle, "title": "Evidence", "custom": resource.Object{"value": "preserved"}})
		}
	}
	handles = append(handles, handles[0])
	records, err := resource.StoredBatch(t.Context(), fake.Client(), resource.Sources, handles, nil, nil)
	if err != nil || len(records) != 130 || records[handles[65]] != nil || records[handles[129]].Obj("custom").Str("value") != "preserved" {
		t.Fatal(records, err)
	}
	requests := fake.Requests()
	if len(requests) != 4 {
		t.Fatal("full reads were not batched or missing handle was not confirmed", requests)
	}
	for _, request := range requests {
		if request.Method != "GET" || request.Query.Get("keys") != "" {
			t.Fatal("write or projected record during fresh read", request)
		}
		if request.Path == "/api/sources/" && len(strings.Split(request.Query.Get("handles"), ",")) > 64 {
			t.Fatal("unbounded handle batch", request)
		}
	}
}

func TestStoredBatchDoesNotTreatPermissionFailureAsMissing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/sources/" {
			w.Header().Set("X-Total-Count", "0")
			testcheck.Check(t).Result(fmt.Fprint(w, "[]"))
			return
		}
		w.WriteHeader(http.StatusForbidden)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"Forbidden"}`))
	}))
	defer server.Close()
	client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: grampsfake.Token}}})
	if err != nil {
		t.Fatal(err)
	}
	if records, err := resource.StoredBatch(t.Context(), client, resource.Sources, []string{"a"}, nil, nil); err == nil || records != nil || resource.IsNotFound(err) {
		t.Fatal("permission failure became a missing record", records, err)
	}
}

func TestStoredBatchAllowsOnlySelectedMissingCreationsWithoutExtraReads(t *testing.T) {
	fake := grampsfake.New(t)
	handles := []string{}
	for i := range 130 {
		handles = append(handles, fmt.Sprintf("source-%d", i))
	}
	fake.Seed(t, "sources", resource.Object{"handle": handles[65], "title": "Recovered", "future": resource.Object{"keep": true}})
	stored, err := resource.StoredBatch(t.Context(), fake.Client(), resource.Sources, handles, handles, nil)
	if err != nil || len(stored) != 130 || stored[handles[65]].Obj("future")["keep"] != true || stored[handles[64]] != nil || len(fake.Requests()) != 3 {
		t.Fatal("optional creations triggered individual reads or lost recovered content", stored, err, fake.Requests())
	}
	start := len(fake.Requests())
	if records, err := resource.StoredBatch(t.Context(), fake.Client(), resource.Sources, []string{"required", "optional"}, []string{"optional"}, nil); err != nil || len(records) != 2 || len(fake.Requests()[start:]) != 2 || fake.Requests()[start+1].Path != "/api/sources/required" {
		t.Fatal("required and optional omissions were not distinguished", records, err, fake.Requests()[start:])
	}
	start = len(fake.Requests())
	for _, optional := range [][]string{{"unrequested"}, {"invalid/path"}} {
		if _, err := resource.StoredBatch(t.Context(), fake.Client(), resource.Sources, []string{"requested"}, optional, nil); err == nil || len(fake.Requests()) != start {
			t.Fatal("invalid optional handles reached the server", optional, err)
		}
	}
}

func TestStoredBatchOptionalOmissionsKeepNativePrivacySemantics(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path == "/api/sources/" {
			w.Header().Set("X-Total-Count", "0")
			testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: grampsfake.Token}}})
	if records, err := resource.StoredBatch(t.Context(), client, resource.Sources, []string{"optional"}, []string{"optional"}, nil); err != nil || records["optional"] != nil || requests != 1 {
		t.Fatal("optional native omission became an individual permission probe", records, requests, err)
	}
}
