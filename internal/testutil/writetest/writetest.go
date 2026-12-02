// Package writetest supplies small fixtures shared by the write package and
// its workflow subpackages' tests.
package writetest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

// ScopedToken returns an unsigned access token scoped to tree.
func ScopedToken(tree string) string {
	return "header." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"tree":%q,"permissions":["UpgradeSchema"]}`, tree))) + ".signature"
}

// Writer returns the Writer of an authenticated client for a test handler.
func Writer(t *testing.T, handler http.HandlerFunc) gramps.Writer {
	return WriterWith(t, gramps.Tokens{Access: "token"}, handler)
}

// WriterWith returns the Writer of a client for a test handler that sends
// tokens.
func WriterWith(t *testing.T, tokens gramps.Tokens, handler http.HandlerFunc) gramps.Writer {
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	_, writer, _ := gramps.New(gramps.Config{URL: srv.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: tokens}})
	return writer
}

// CancelAfterWrite returns the Writer of an authenticated client for fake and
// a context the client cancels once the first mutating response has been
// received, as an interrupt arriving after commit would.
func CancelAfterWrite(fake *grampsfake.Server) (gramps.Writer, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	_, writer, _ := gramps.New(gramps.Config{URL: fake.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: grampsfake.Token}}, OnRequest: func(metric gramps.RequestMetric) {
		if metric.Method != "GET" && !metric.Failed {
			cancel()
		}
	}})
	return writer, ctx
}

// Note returns a new research note record with text.
func Note(text string) resource.Object {
	return resource.Object{"_class": "Note", "type": "Research", "text": resource.Object{"_class": "StyledText", "string": text, "tags": []any{}}, "tag_list": []string{}}
}

// RequestCalls lists the fake's requests as "METHOD path".
func RequestCalls(fake *grampsfake.Server) []string {
	calls := []string{}
	for _, request := range fake.Requests() {
		calls = append(calls, request.Method+" "+request.Path)
	}
	return calls
}

// ReadBody decodes a request's JSON body, returning nil when it is invalid.
func ReadBody(r *http.Request) []byte {
	var body json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil
	}
	return body
}

// OriginalFile writes text to a new temporary file and returns its path.
func OriginalFile(t testing.TB, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "original.bin")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Document reads a write's document, such as a result value, preview or failure details, by key: an Object as it is, and a typed document decoded as the command's output would print it.
func Document(t testing.TB, value any) resource.Object {
	t.Helper()
	if document, ok := value.(resource.Object); ok {
		return document
	}
	document, err := resource.ObjectOf(value)
	if err != nil {
		t.Fatal(err)
	}
	return document
}
