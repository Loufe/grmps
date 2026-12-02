// Package grampsfake supplies a synchronized record server for workflow tests.
// It implements only the record, metadata, history and sign-in operations
// those tests need, routed through http.ServeMux patterns that exist in the
// pinned OpenAPI document, and answers with the success statuses that document
// lists. It rejects written records as the server's validation does, but does
// not model the server's normalization or all its defaults; disposable-server
// tests cover those. Tests that need to observe, delay or fail a request
// register an Override instead of wrapping the fake in their own server;
// transport failures belong in separate, purpose-built handlers.
package grampsfake

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

const Token = "fake-token"

// APIVersion is the Gramps Web API version the fake reports: a release of
// the pinned minor, as a server reports its full version.
const APIVersion = schema.OpenAPIVersion + ".0"

// Request holds a request without authentication headers. Snapshots own their
// body and query data, so tests cannot mutate the server's request history.
type Request struct {
	Method, Path string
	Query        url.Values
	Body         []byte
}

// OverrideFunc serves one overridden request. next serves any request with the
// fake's own routes, without recording it again, so an override can forward
// the original request, commit it and lose the response, or apply a related
// change such as the deletion that follows a native merge.
type OverrideFunc func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc)

type Server struct {
	t            testing.TB
	URL          string
	mu           sync.Mutex
	records      map[string][]resource.Object
	nextID       map[string]int
	change       int
	requests     []Request
	files        map[string][]byte
	bookmarks    map[string][]string
	metadata     resource.Object
	transactions []resource.Object
	changes      int
	tokens       []string
	signIn       signIn
	routes       *http.ServeMux
	patterns     []string
	overrides    map[string]OverrideFunc
	overrideMux  *http.ServeMux
	known        map[string]bool
}

func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{
		t:       t,
		records: map[string][]resource.Object{}, nextID: map[string]int{}, files: map[string][]byte{}, bookmarks: map[string][]string{},
		metadata:    resource.Object{"database": map[string]any{"id": "fake-tree", "name": "Fake tree"}, "gramps_webapi": map[string]any{"version": APIVersion}},
		tokens:      []string{Token},
		routes:      http.NewServeMux(),
		overrides:   map[string]OverrideFunc{},
		overrideMux: http.NewServeMux(),
		known:       map[string]bool{},
	}
	s.register()
	httpServer := httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = httpServer.URL
	t.Cleanup(httpServer.Close)
	return s
}

// Handler serves a purpose-built handler behind the requests every client
// makes before its own, answering metadata/server/, which a sign-in and a
// refresh read, with APIVersion.
func Handler(t testing.TB, handler http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/metadata/server/" {
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"gramps_webapi":{"version":%q}}`, APIVersion))
			return
		}
		handler(w, r)
	})
}

// Client returns a new authenticated client for the fake.
func (s *Server) Client() *gramps.Client { return s.Writer().Client() }

// Writer returns the Writer of a new authenticated client for the fake, for
// tests that change it.
func (s *Server) Writer() gramps.Writer { return s.WriterWith(gramps.Tokens{Access: Token}) }

// WriterWith returns the Writer of a new client for the fake that sends
// tokens; AcceptTokens makes the fake accept an access token other than Token.
func (s *Server) WriterWith(tokens gramps.Tokens) gramps.Writer {
	_, writer, err := gramps.New(gramps.Config{URL: s.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: tokens}})
	if err != nil {
		panic(err)
	}
	return writer
}

// Override serves requests matching an http.ServeMux pattern with handler
// instead of the fake's own route, replacing any earlier override with the
// same pattern; a nil handler removes it. Overrides see requests after they
// are recorded and authenticated, and take precedence over every fake route.
// Patterns other than the catch-all "/" must name an operation of the pinned
// OpenAPI document.
func (s *Server) Override(pattern string, handler OverrideFunc) {
	if pattern != "/" && !Documented(pattern) {
		panic("fake override is not a pinned API operation: " + pattern)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if handler == nil {
		delete(s.overrides, pattern)
	} else {
		s.overrides[pattern] = handler
	}
	mux := http.NewServeMux()
	for pattern, handler := range s.overrides {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { handler(w, r, s.routes.ServeHTTP) })
	}
	s.overrideMux = mux
}

// AcceptTokens lets requests authenticate with other bearer tokens, such as
// test tokens carrying JWT permission claims.
func (s *Server) AcceptTokens(tokens ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = append(s.tokens, tokens...)
}

// SetMetadata replaces the metadata/ response, whose gramps_webapi section
// metadata/server/ returns. The default identifies the fake tree and the
// pinned API version.
func (s *Server) SetMetadata(metadata resource.Object) {
	copy := clone(metadata)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.metadata = copy
}

// Seed installs full records, replacing records with the same handle, in one
// native history transaction. It owns deep copies, including nested fields and
// exact JSON numbers.
func (s *Server) Seed(t testing.TB, collection string, records ...resource.Object) {
	t.Helper()
	kind, found := resource.Find(collection)
	if !found {
		t.Fatalf("unknown fake collection %s", collection)
	}
	copies := make([]resource.Object, len(records))
	for i, record := range records {
		if record.Str("handle") == "" {
			t.Fatal("fake records need a handle")
		}
		copy, err := resource.Clone(record)
		if err != nil {
			t.Fatal(err)
		}
		copies[i] = copy
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changes := []change{}
	for _, copy := range copies {
		checker := recordChecker{kind, s.known}
		checker.learn(checker.root(), map[string]any(copy))
		var before resource.Object
		if i := s.index(kind.Name, copy.Str("handle")); i < 0 {
			s.records[kind.Name] = append(s.records[kind.Name], copy)
		} else {
			before = s.records[kind.Name][i]
			s.records[kind.Name][i] = copy
		}
		changes = append(changes, change{kind, before, clone(copy)})
	}
	s.commit("Seed "+kind.Name, changes)
}

func (s *Server) SeedJSON(t testing.TB, collection, data string) {
	t.Helper()
	var record resource.Object
	if err := jsoninput.Decode([]byte(data), &record); err != nil {
		t.Fatal(err)
	}
	s.Seed(t, collection, record)
}

// SeedBookmarks replaces one native bookmark namespace's ordered handles.
func (s *Server) SeedBookmarks(t testing.TB, namespace string, handles ...string) {
	t.Helper()
	kind, found := resource.Find(namespace)
	if !found || kind == resource.Tags {
		t.Fatalf("unknown fake bookmark namespace %s", namespace)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bookmarks[kind.Name] = slices.Clone(handles)
}

// SeedFile replaces the bytes served for a seeded media record.
func (s *Server) SeedFile(t testing.TB, handle string, data []byte) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index("media", handle) < 0 {
		t.Fatalf("fake media file needs a seeded media record %s", handle)
	}
	s.files[handle] = slices.Clone(data)
}

func (s *Server) Bookmarks(kind resource.Type) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.bookmarks[kind.Name])
}

func (s *Server) Records(kind resource.Type) []resource.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := []resource.Object{}
	for _, record := range s.records[kind.Name] {
		result = append(result, clone(record))
	}
	return result
}

func (s *Server) Record(kind resource.Type, handle string) resource.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(kind.Name, handle); i >= 0 {
		return clone(s.records[kind.Name][i])
	}
	return nil
}

// LatestTransaction returns the newest native history transaction ID, or "0"
// before any seeding or write.
func (s *Server) LatestTransaction() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strconv.Itoa(len(s.transactions))
}

func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := slices.Clone(s.requests)
	for i := range result {
		result[i].Body = slices.Clone(result[i].Body)
		result[i].Query = url.Values{}
		for key, values := range s.requests[i].Query {
			result[i].Query[key] = slices.Clone(values)
		}
	}
	return result
}

func clone(record resource.Object) resource.Object {
	copy, err := resource.Clone(record)
	if err != nil {
		panic(err) // All stored records have already passed JSON encoding.
	}
	return copy
}

func (s *Server) index(collection, handle string) int {
	return slices.IndexFunc(s.records[collection], func(r resource.Object) bool { return r.Str("handle") == handle })
}

// failure answers in the server's error shape (pinned gramps-web-api
// api/util.py:721-740 abort_with_message).
func (s *Server) failure(w http.ResponseWriter, status int, message string) {
	s.respond(w, status, resource.Object{"error": map[string]any{"code": status, "message": message}})
}

func (s *Server) encode(w http.ResponseWriter, value any) { s.respond(w, http.StatusOK, value) }

func (s *Server) respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	testcheck.Check(s.t).Error(json.NewEncoder(w).Encode(value))
}

// serve records every request and authenticates all but a sign-in or
// refresh, which carry their own credentials, then dispatches it to an
// override or a fake route. Overrides run without the server lock, so they can
// inspect and seed records; each fake route holds it for the whole request.
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.failure(w, 400, "cannot read request body")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.mu.Lock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Body: body})
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	authorized := bearer && slices.Contains(s.tokens, token)
	overrides := s.overrideMux
	s.mu.Unlock()
	if !authorized && !publicRoute(r) {
		s.failure(w, 401, "fake server requires its test token")
		return
	}
	// Mux.Handler finds a match without setting path values; ServeHTTP sets them.
	if _, pattern := overrides.Handler(r); pattern != "" {
		overrides.ServeHTTP(w, r)
		return
	}
	s.routes.ServeHTTP(w, r)
}

// route registers one locked fake route; TestEveryRouteIsAPinnedAPIOperation
// tests every pattern against the pinned OpenAPI document. A route that
// answers with a success status its operation does not document fails the
// test; operations documenting no success status leave it unchecked.
func (s *Server) route(pattern string, handler func(http.ResponseWriter, *http.Request, []byte)) {
	s.patterns = append(s.patterns, pattern)
	documented := successStatuses(pattern)
	s.routes.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			s.failure(w, 400, "cannot read request body")
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		handler(recorder, r, body)
		if recorder.status < 300 && len(documented) > 0 && !slices.Contains(documented, recorder.status) {
			s.t.Errorf("fake %s answered %d; the pinned API documents %v", pattern, recorder.status, documented)
		}
	})
}

// statusRecorder keeps the status a route answered with.
type statusRecorder struct {
	http.ResponseWriter
	status int
	sent   bool
}

func (r *statusRecorder) WriteHeader(status int) {
	if !r.sent {
		r.status, r.sent = status, true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(data []byte) (int, error) {
	r.sent = true
	return r.ResponseWriter.Write(data)
}

// successStatuses lists the success statuses documented for a pattern's
// operations.
func successStatuses(pattern string) []int {
	statuses := []int{}
	for _, operation := range documentedOperations(pattern) {
		for key := range schema.FindOperation(operation.Path, operation.Method).Responses {
			if status, err := strconv.Atoi(key); err == nil && status < 300 {
				statuses = append(statuses, status)
			}
		}
	}
	return statuses
}

// Documented reports whether a "METHOD /path" ServeMux pattern matches an
// operation of the pinned OpenAPI document. A wildcard segment matches any
// documented segment and a trailing {$} only anchors the path.
func Documented(pattern string) bool { return len(documentedOperations(pattern)) > 0 }

func documentedOperations(pattern string) []endpoint.APIOperation {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		return nil
	}
	segments := strings.Split(strings.TrimSuffix(path, "{$}"), "/")
	var operations []endpoint.APIOperation
	for _, operation := range endpoint.APICoverage {
		documented := strings.Split(operation.Path, "/")
		if operation.Method != method || len(documented) != len(segments) {
			continue
		}
		matches := true
		for i, segment := range segments {
			matches = matches && (strings.HasPrefix(segment, "{") || strings.HasPrefix(documented[i], "{") || segment == documented[i])
		}
		if matches {
			operations = append(operations, operation)
		}
	}
	return operations
}

func (s *Server) register() {
	s.route("GET /api/users/-/{$}", func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		s.encode(w, resource.Object{"name": "Test", "tree": "fake-tree"})
	})
	s.route("GET /api/metadata/{$}", func(w http.ResponseWriter, _ *http.Request, _ []byte) { s.encode(w, s.metadata) })
	s.route("GET /api/metadata/server/{$}", func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		s.encode(w, resource.Object{"gramps_webapi": s.metadata["gramps_webapi"]})
	})
	s.route("POST /api/token/{$}", s.login)
	s.route("POST /api/token/refresh/{$}", s.refreshAccess)
	s.route("GET /api/transactions/history/{$}", s.historyList)
	s.route("GET /api/transactions/history/{id}", s.historyTransaction)
	s.route("GET /api/transactions/history/objects/{class}/{handle}", s.objectHistory)
	s.route("GET /api/bookmarks/{$}", s.bookmarkCatalog)
	s.route("PUT /api/bookmarks/{namespace}/{handle}", s.bookmarkEdit)
	s.route("DELETE /api/bookmarks/{namespace}/{handle}", s.bookmarkEdit)
	s.route("POST /api/objects/{$}", s.createObjects)
	s.route("GET /api/media/{handle}/file", s.mediaFile)
	for _, kind := range resource.Types {
		base := "/api/" + kind.Name + "/"
		create := s.recordWrite(kind)
		if kind == resource.Media {
			create = s.mediaUpload
		}
		s.route("GET "+base+"{$}", s.recordList(kind))
		s.route("POST "+base+"{$}", create)
		s.route("POST "+base+"query/{$}", func(w http.ResponseWriter, _ *http.Request, body []byte) { s.queryDiscovery(w, kind, body) })
		s.route("GET "+base+"{handle}", s.recordGet(kind))
		s.route("PUT "+base+"{handle}", s.recordWrite(kind))
		s.route("DELETE "+base+"{handle}", s.recordDelete(kind))
	}
	s.routes.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { s.failure(w, 404, "unsupported fake endpoint") })
}

// page writes the total and, when page is provided, one page of rows. Gramps
// only paginates when page is provided; pagesize alone is not a cap.
func (s *Server) page(w http.ResponseWriter, query url.Values, rows []resource.Object) {
	w.Header().Set("X-Total-Count", strconv.Itoa(len(rows)))
	if query.Has("page") {
		page, pageErr := strconv.Atoi(query.Get("page"))
		size := 20
		var sizeErr error
		if query.Has("pagesize") {
			size, sizeErr = strconv.Atoi(query.Get("pagesize"))
		}
		if pageErr != nil || sizeErr != nil || page < 1 || size < 1 || page > 1_000_000 || size > 1_000_000 {
			s.failure(w, 400, "invalid fake pagination")
			return
		}
		start := min((page-1)*size, len(rows))
		rows = rows[start:min(start+size, len(rows))]
	}
	s.encode(w, rows)
}
