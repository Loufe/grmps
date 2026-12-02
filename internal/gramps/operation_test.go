package gramps

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/resource/schema"
)

// TestEveryReadOnlyOperationIsAPinnedAPIOperation checks the table against the
// server contract: each row is a pinned operation, each flag is one of its
// query arguments, and the slashless form of a route is not another operation.
func TestEveryReadOnlyOperationIsAPinnedAPIOperation(t *testing.T) {
	for _, row := range readOnlyOperations {
		operation := schema.FindOperation("/api/"+row.route, row.method)
		if operation == nil {
			t.Errorf("%s %s is not in the pinned OpenAPI document", row.method, row.route)
			continue
		}
		if trimmed := strings.TrimSuffix(row.route, "/"); trimmed != row.route && schema.FindOperation("/api/"+trimmed, row.method) != nil {
			t.Errorf("%s %s without its slash is another pinned operation", row.method, row.route)
		}
		if row.flag == "" {
			continue
		}
		documented := false
		for _, parameter := range operation.Parameters {
			documented = documented || parameter["in"] == "query" && parameter["name"] == row.flag
		}
		if !documented {
			t.Errorf("%s %s has no %s query argument", row.method, row.route, row.flag)
		}
	}
}

func TestReadOperationRequiresAnExactReadRoute(t *testing.T) {
	for _, path := range []string{"people/query", "/people/query/", "/api/people/query/?language=en", "api/tags/query", "people%2Fquery/", "parsers/dna-match", "/api/parsers/dna-match"} {
		if !ReadOperation("post", path) {
			t.Error("read not recognized", path)
		}
	}
	for _, path := range []string{"person/query", "people/query/extra", "people/query//", "people/../query", "people/query/#fragment", "https://example.org/api/people/query/", "//example.org/api/people/query/", "unknown/query/", "people/", "parsers/dna-match/extra", "parsers/dna-match/", "parsers/unknown", "exporters/gramps/file", "importers/gramps/file?dry_run=true"} {
		if ReadOperation("POST", path) {
			t.Error("operation classified as a read", path)
		}
	}
	if ReadOperation("DELETE", "people/query/") || !ReadOperation("OPTIONS", "people/") {
		t.Fatal("incorrect HTTP operation classification")
	}
}

// TestDoSendsOnlyReadOnlyOperations checks that Do admits a non-GET request by
// its operation, including a query condition, and that the Writer refuses a
// safe method; a refused request never reaches the server.
func TestDoSendsOnlyReadOnlyOperations(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { sent = append(sent, r.Method+" "+r.URL.RequestURI()) }))
	defer srv.Close()
	client, writer, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.tokens.Access = "token"
	for _, request := range []Request{
		{Method: "post", Path: "people/query/"},
		{Method: "POST", Path: "media/M1/ocr"},
		{Method: "POST", Path: "importers/gramps/file?dry_run=true"},
	} {
		if _, err := client.Do(context.Background(), request); err != nil {
			t.Fatal(request.Path, err)
		}
	}
	var before *BeforeDispatchError
	for _, request := range []Request{
		{Method: "POST", Path: "notes/"},
		{Method: "PUT", Path: "people/query/"},
		{Method: "POST", Path: "media//ocr"},
		{Method: "POST", Path: "importers/gramps/file"},
		{Method: "POST", Path: "importers/gramps/file?dry_run=false"},
		{Method: "POST", Path: "importers/gramps/file?dry_run=true", Query: map[string][]string{"dry_run": {"false"}}},
	} {
		if _, err := client.Do(context.Background(), request); !errors.As(err, &before) {
			t.Fatalf("Do sent %s %s: %v", request.Method, request.Path, err)
		}
	}
	if _, err := writer.Do(context.Background(), Request{Method: "head", Path: "notes/"}); !errors.As(err, &before) {
		t.Fatalf("Writer sent a safe method: %v", err)
	}
	if _, err := (Writer{}).Do(context.Background(), Request{Method: "POST", Path: "notes/"}); !errors.As(err, &before) {
		t.Fatalf("zero Writer sent: %v", err)
	}
	want := []string{"POST /api/people/query/", "POST /api/media/M1/ocr", "POST /api/importers/gramps/file?dry_run=true"}
	if strings.Join(sent, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent %q", sent)
	}
}
