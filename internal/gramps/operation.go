package gramps

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// operation is a non-GET API operation that changes neither the tree nor its
// settings. route is the pinned OpenAPI path after /api/, where a {name}
// segment matches any one non-empty segment; like the server, which redirects
// it, a route ending in a slash also matches without one. A non-empty flag
// names a query argument the request must carry once, with the value true.
type operation struct {
	method, route, flag string
	// reads marks an operation that returns data computed from its input or
	// the tree; the others start a job that produces a download or a check.
	reads bool
}

// readOnlyOperations are the operations Client.Do sends besides GET, HEAD and
// OPTIONS. Every other request needs the client's Writer.
var readOnlyOperations = []operation{
	{method: http.MethodPost, route: "people/query/", reads: true},
	{method: http.MethodPost, route: "families/query/", reads: true},
	{method: http.MethodPost, route: "events/query/", reads: true},
	{method: http.MethodPost, route: "places/query/", reads: true},
	{method: http.MethodPost, route: "citations/query/", reads: true},
	{method: http.MethodPost, route: "sources/query/", reads: true},
	{method: http.MethodPost, route: "repositories/query/", reads: true},
	{method: http.MethodPost, route: "media/query/", reads: true},
	{method: http.MethodPost, route: "notes/query/", reads: true},
	{method: http.MethodPost, route: "tags/query/", reads: true},
	// The DNA parser reads only its input.
	{method: http.MethodPost, route: "parsers/dna-match", reads: true},
	// OCR reads one media file.
	{method: http.MethodPost, route: "media/{handle}/ocr"},
	// Exports, reports and the media archive write a download, not the tree.
	{method: http.MethodPost, route: "exporters/{extension}/file"},
	{method: http.MethodPost, route: "reports/{report_id}/file"},
	{method: http.MethodPost, route: "media/archive/"},
	{method: http.MethodPost, route: "trees/{tree_id}/verify"},
	// The search index is derived from the tree and holds no records or settings.
	{method: http.MethodPost, route: "search/index/"},
	// The server computes a dry-run import or restore without changing the tree.
	{method: http.MethodPost, route: "importers/{extension}/file", flag: "dry_run"},
	{method: http.MethodPost, route: "importers/{extension}/file/restore", flag: "dry_run"},
}

// findReadOnly returns the operation in readOnlyOperations that a request
// with method, route and query performs.
func findReadOnly(method, route string, query url.Values) (operation, bool) {
	method = strings.ToUpper(method)
	for _, candidate := range readOnlyOperations {
		if candidate.matches(method, route, query) {
			return candidate, true
		}
	}
	return operation{}, false
}

func (o operation) matches(method, route string, query url.Values) bool {
	want := strings.Split(strings.TrimSuffix(o.route, "/"), "/")
	got := strings.Split(strings.TrimSuffix(route, "/"), "/")
	if o.method != method || len(want) != len(got) || strings.HasSuffix(route, "/") && !strings.HasSuffix(o.route, "/") {
		return false
	}
	for i, segment := range want {
		if strings.HasPrefix(segment, "{") && got[i] == "" || !strings.HasPrefix(segment, "{") && got[i] != segment {
			return false
		}
	}
	return o.flag == "" || slices.Equal(query[o.flag], []string{"true"})
}

// ReadOperation reports whether method and path, relative to /api/, only read:
// a safe method or an operation in readOnlyOperations that returns data. The
// api command sends the operations that start a job on its write path.
func ReadOperation(method, path string) bool {
	found, ok := Request{Method: method, Path: path}.operation()
	return SafeMethod(method) || ok && found.reads
}

// ReadOnly reports whether r changes neither the tree nor its settings: a
// safe method or any operation in readOnlyOperations, including one that
// starts a job, such as a dry-run import.
func (r Request) ReadOnly() bool {
	_, ok := r.operation()
	return SafeMethod(r.Method) || ok
}

// operation returns the operation in readOnlyOperations that r performs.
func (r Request) operation() (operation, bool) {
	route, query, err := resolve(r.Path, r.Query)
	if err != nil {
		return operation{}, false
	}
	return findReadOnly(r.Method, route, query)
}
