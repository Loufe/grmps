// Package grampsconformance exercises the shared fake and pinned server
// behavior with the same client requests against a fresh tree.
package grampsconformance

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// Run checks the scenarios through writer, whose client is authenticated
// with the access token access.
func Run(t *testing.T, writer gramps.Writer, access string) {
	t.Helper()
	target := server{writer: writer, access: access}
	for _, scenario := range []struct {
		name string
		run  func(*testing.T, server)
	}{
		{"records", records},
		{"list and paging", list},
		{"query", query},
		{"history", history},
		{"bookmarks", bookmarks},
		{"errors", failures},
		{"write validation", writeValidation},
	} {
		t.Run(scenario.name, func(t *testing.T) { scenario.run(t, target) })
	}
}

// server is the API under test: a client's Writer and its access token.
type server struct {
	writer gramps.Writer
	access string
}

// do sends request with the client, or its Writer when the method is unsafe.
func (s server) do(t *testing.T, request gramps.Request) (*gramps.Response, error) {
	if gramps.SafeMethod(request.Method) {
		return s.writer.Client().Do(t.Context(), request)
	}
	return s.writer.Do(t.Context(), request)
}

func send(t *testing.T, client server, request gramps.Request, status int) *gramps.Response {
	t.Helper()
	response, err := client.do(t, request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("%s %s: status %d, want %d", request.Method, request.Path, response.StatusCode, status)
	}
	return response
}

func decode[T any](t *testing.T, response *gramps.Response) T {
	t.Helper()
	var value T
	if err := jsoninput.Decode(response.Body, &value); err != nil {
		t.Fatalf("invalid response %s: %v", response.Body, err)
	}
	return value
}

func get(t *testing.T, client server, path string, query url.Values) *gramps.Response {
	t.Helper()
	return send(t, client, gramps.Request{Method: http.MethodGet, Path: path, Query: query}, http.StatusOK)
}

func writeRecord(t *testing.T, client server, method, path, body string, status int, class, action, handle string) resource.Object {
	t.Helper()
	var data []byte
	if body != "" {
		data = []byte(body)
	}
	response := send(t, client, gramps.Request{Method: method, Path: path, Body: data}, status)
	rows := decode[[]resource.Object](t, response)
	if len(rows) != 1 || rows[0].Str("_class") != class || rows[0].Str("type") != action || rows[0].Str("handle") != handle || response.Header.Get("X-Total-Count") != "1" {
		t.Fatalf("%s %s: wrong receipt or total: %s, %v", method, path, response.Body, response.Header.Get("X-Total-Count"))
	}
	return rows[0]
}

func create(t *testing.T, client server, collection, class, handle, body string) resource.Object {
	t.Helper()
	return writeRecord(t, client, http.MethodPost, collection+"/", body, http.StatusCreated, class, "add", handle).Obj("new")
}

func records(t *testing.T, client server) {
	const path = "notes/conformance-note"
	created := create(t, client, "notes", "Note", "conformance-note", `{"handle":"conformance-note","type":"Research","text":{"_class":"StyledText","string":"\ttext\n","tags":[]}}`)
	if created.Str("gramps_id") == "" || created.Obj("text").Str("string") != "\ttext\n" || created.Obj("text").Str("_class") != "StyledText" {
		t.Errorf("created note lost native fields: %v", created)
	}
	read := get(t, client, path, nil)
	got := decode[resource.Object](t, read)
	if got.Str("gramps_id") != created.Str("gramps_id") || got.Obj("text").Str("string") != "\ttext\n" || got["_class"] != nil {
		t.Errorf("read did not return the rendered stored note: %v", got)
	}
	update := `{"handle":"conformance-note","gramps_id":"` + created.Str("gramps_id") + `","type":"Research","text":{"_class":"StyledText","string":"Edited","tags":[]}}`
	edited := writeRecord(t, client, http.MethodPut, path, update, http.StatusOK, "Note", "update", "conformance-note")
	got = decode[resource.Object](t, get(t, client, path, nil))
	if got.Obj("text").Str("string") != "Edited" || edited.Obj("old").Obj("text").Str("string") != "\ttext\n" || edited.Obj("new").Obj("text").Str("string") != "Edited" {
		t.Errorf("update lost the old or new note: %v, %v", edited, got)
	}
	// A plain read's ETag is the validator an update checks.
	_, err := client.do(t, gramps.Request{Method: http.MethodPut, Path: path, Body: []byte(update), IfMatch: read.Header.Get("ETag")})
	var stale *gramps.APIError
	if read.Header.Get("ETag") == "" || !errors.As(err, &stale) || stale.StatusCode != http.StatusPreconditionFailed || stale.Message != "Resource does not match provided ETag" {
		t.Errorf("an update with a superseded ETag was not refused: %v", err)
	}
	// Any other read's ETag hashes its body, which an update refuses.
	_, err = client.do(t, gramps.Request{Method: http.MethodPut, Path: path, Body: []byte(update), IfMatch: get(t, client, path, url.Values{"backlinks": {"true"}}).Header.Get("ETag")})
	if !errors.As(err, &stale) || stale.StatusCode != http.StatusPreconditionFailed {
		t.Errorf("an update with a projected read's ETag was not refused: %v", err)
	}
	send(t, client, gramps.Request{Method: http.MethodPut, Path: path, Body: []byte(update), IfMatch: get(t, client, path, nil).Header.Get("ETag")}, http.StatusOK)
	deleted := writeRecord(t, client, http.MethodDelete, path, "", http.StatusOK, "Note", "delete", "conformance-note")
	if deleted.Obj("old").Obj("text").Str("string") != "Edited" || deleted["new"] != nil {
		t.Errorf("wrong deleted state: %v", deleted)
	}
	wantError(t, client, http.MethodGet, path, "", http.StatusNotFound, `{"code":404,"status":"Not Found"}`)
}

func list(t *testing.T, client server) {
	create(t, client, "tags", "Tag", "conformance-tag", `{"handle":"conformance-tag","name":"Conformance","color":"#000000","priority":0}`)
	// Lists are ordered by Gramps ID, which sorts differently from insertion,
	// handle and title order.
	for _, source := range []struct{ handle, body string }{
		{"conformance-s2", `{"handle":"conformance-s2","gramps_id":"C0003","title":"First","tag_list":["conformance-tag"]}`},
		{"conformance-s3", `{"handle":"conformance-s3","gramps_id":"C0001","title":"Third","tag_list":["conformance-tag"]}`},
		{"conformance-s1", `{"handle":"conformance-s1","gramps_id":"C0002","title":"Second","tag_list":["conformance-tag"]}`},
		{"conformance-s4", `{"handle":"conformance-s4","gramps_id":"C0004","title":"Ordinary source"}`},
	} {
		create(t, client, "sources", "Source", source.handle, source.body)
	}
	params := url.Values{"rules": {`{"function":"and","rules":[{"name":"HasTag","values":["Conformance"]}]}`}, "keys": {"handle,title"}, "pagesize": {"1"}}
	checkList(t, get(t, client, "sources/", params), "3", []string{"conformance-s3", "conformance-s1", "conformance-s2"})
	params.Set("page", "2")
	checkList(t, get(t, client, "sources/", params), "3", []string{"conformance-s1"})
	params.Set("page", "4")
	checkList(t, get(t, client, "sources/", params), "3", nil)
	// An unknown keys field is dropped, not refused (gramps-web-api v3.26.1
	// api/resources/emit.py:122,136); readFlags.checkKeys refuses it first.
	unknown := get(t, client, "sources/", url.Values{"keys": {"invented"}, "page": {"1"}, "pagesize": {"1"}})
	if rows := decode[[]resource.Object](t, unknown); len(rows) != 1 || len(rows[0]) != 0 {
		t.Errorf("an unknown keys field no longer returns empty records: %s", unknown.Body)
	}
}

func checkList(t *testing.T, response *gramps.Response, total string, handles []string) {
	t.Helper()
	rows := decode[[]resource.Object](t, response)
	actual := make([]string, 0, len(rows))
	for _, row := range rows {
		if len(row) != 2 || row.Str("title") == "" {
			t.Errorf("wrong field projection: %v", row)
		}
		actual = append(actual, row.Str("handle"))
	}
	if rows == nil || !slices.Equal(actual, handles) || response.Header.Get("X-Total-Count") != total {
		t.Errorf("wrong collection page: %s, total %q", response.Body, response.Header.Get("X-Total-Count"))
	}
}

// query pages through the identity query of every type with Gramps IDs and
// reads family memberships, as grmps sends both.
func query(t *testing.T, client server) {
	var records []string
	for _, kind := range resource.Types {
		for _, n := range []string{"2", "1", "3"} {
			if kind.HasIDs() {
				records = append(records, fmt.Sprintf(`{"_class":%q,"handle":"conformance-%s-q%s","gramps_id":"Q900%s"}`, resource.Class(kind), kind.Name, n, n))
			}
		}
	}
	send(t, client, gramps.Request{Method: http.MethodPost, Path: "objects/", Body: []byte("[" + strings.Join(records, ",") + "]")}, http.StatusCreated)
	for _, kind := range resource.Types {
		if !kind.HasIDs() {
			continue
		}
		t.Run(kind.Name, func(t *testing.T) {
			handle := "conformance-" + kind.Name + "-q"
			page := resource.IDQuery([]string{"Q9002", "Q9001"})
			page.Limit = 1
			checkQuery(t, client, kind, page, handle+"1", "Q9001", handle+"1", "")
			page.After, page.Count = handle+"1", true
			checkQuery(t, client, kind, page, handle+"2", "Q9002", "", "2")
		})
	}
	send(t, client, gramps.Request{Method: http.MethodPost, Path: "objects/", Body: []byte(`[{"_class":"Person","handle":"conformance-parent"},{"_class":"Person","handle":"conformance-child"},{"_class":"Person","handle":"conformance-other"}]`)}, http.StatusCreated)
	send(t, client, gramps.Request{Method: http.MethodPost, Path: "objects/", Body: []byte(`[{"_class":"Family","handle":"conformance-f1","mother_handle":"conformance-parent"},{"_class":"Family","handle":"conformance-f2","child_ref_list":[{"_class":"ChildRef","ref":"conformance-child"}]},{"_class":"Family","handle":"conformance-f3","father_handle":"conformance-other"}]`)}, http.StatusCreated)
	families, err := resource.FamiliesForPeople(t.Context(), client.writer.Client(), []string{"conformance-child", "conformance-parent"})
	if err != nil || len(families) != 2 || families[0].Str("handle") != "conformance-f1" || families[1].Str("handle") != "conformance-f2" {
		t.Errorf("wrong family memberships: %v, %v", families, err)
	}
}

func checkQuery(t *testing.T, client server, kind resource.Type, query resource.StructuredQuery, handle, id, cursor, total string) {
	t.Helper()
	body, err := resource.Encode(query)
	if err != nil {
		t.Fatal(err)
	}
	response := send(t, client, gramps.Request{Method: http.MethodPost, Path: kind.Name + "/query/", Body: body}, http.StatusOK)
	result := decode[resource.Object](t, response)
	items := resource.List(result["items"])
	if len(items) != 1 || len(items[0]) != 2 || items[0].Str("handle") != handle || items[0].Str("gramps_id") != id {
		t.Errorf("wrong query page: %v", result)
	}
	next, present := result["next_after"]
	if !present || (cursor == "" && next != nil) || (cursor != "" && next != cursor) {
		t.Errorf("wrong query cursor: %v", result)
	}
	if actual := response.Header.Get("X-Total-Count"); actual != total {
		t.Errorf("query total = %q, want %q", actual, total)
	}
}

func history(t *testing.T, client server) {
	const listPath = "transactions/history/"
	initial := get(t, client, listPath, url.Values{"sort": {"-id"}, "page": {"1"}, "pagesize": {"1"}})
	rows := decode[[]resource.Object](t, initial)
	afterID := "0"
	if len(rows) > 0 {
		afterID = rows[0].Str("id")
	}
	const handle = "conformance-history"
	create(t, client, "people", "Person", handle, `{"handle":"conformance-history","gramps_id":"I9101","gender":1}`)
	writeRecord(t, client, http.MethodPut, "people/"+handle, `{"handle":"conformance-history","gramps_id":"I9101","gender":0}`, http.StatusOK, "Person", "update", handle)
	page := get(t, client, listPath, url.Values{"after_id": {afterID}, "sort": {"-id"}, "page": {"1"}, "pagesize": {"1"}})
	rows = decode[[]resource.Object](t, page)
	if len(rows) != 1 || page.Header.Get("X-Total-Count") != "2" || rows[0].Str("description") != "Edit Person" {
		t.Fatalf("wrong newest history page: %s, total %q", page.Body, page.Header.Get("X-Total-Count"))
	}
	changes := resource.List(rows[0]["changes"])
	if len(changes) != 1 || changes[0].Str("trans_type") != "1" || changes[0].Str("obj_handle") != handle || changes[0]["old_data"] != nil || changes[0]["new_data"] != nil {
		t.Errorf("wrong history list change: %v", changes)
	}
	object := get(t, client, listPath+"objects/Person/"+handle, url.Values{"old": {"true"}, "new": {"true"}})
	changes = decode[[]resource.Object](t, object)
	if len(changes) != 2 || object.Header.Get("X-Total-Count") != "2" || changes[0].Str("trans_type") != "0" || changes[1].Str("transaction_id") != rows[0].Str("id") || changes[1].Obj("old_data").Str("gender") != "1" || changes[1].Obj("new_data").Str("gender") != "0" {
		t.Fatalf("object history lost the changes or their order: %s", object.Body)
	}
	add := decode[resource.Object](t, get(t, client, listPath+changes[0].Str("transaction_id"), url.Values{"old": {"true"}, "new": {"true"}}))
	changes = resource.List(add["changes"])
	if old, ok := changes[0]["old_data"].(map[string]any); add.Str("id") == "" || add["description"] != nil || len(changes) != 1 || changes[0].Obj("new_data").Str("gramps_id") != "I9101" || !ok || len(old) != 0 {
		t.Errorf("wrong create transaction state: %v", add)
	}
}

func bookmarks(t *testing.T, client server) {
	const prefix = "bookmarks/people/"
	create(t, client, "people", "Person", "conformance-b1", `{"handle":"conformance-b1","gramps_id":"I9201"}`)
	create(t, client, "people", "Person", "conformance-b2", `{"handle":"conformance-b2","gramps_id":"I9202"}`)
	checkBookmarks(t, client, nil)
	for _, handle := range []string{"conformance-b2", "conformance-b1", "conformance-b2"} {
		response := send(t, client, gramps.Request{Method: http.MethodPut, Path: prefix + handle}, http.StatusOK)
		if len(response.Body) != 0 {
			t.Errorf("bookmark PUT returned a body: %s", response.Body)
		}
	}
	checkBookmarks(t, client, []string{"conformance-b2", "conformance-b1"})
	response := send(t, client, gramps.Request{Method: http.MethodDelete, Path: prefix + "conformance-b2"}, http.StatusOK)
	if len(response.Body) != 0 {
		t.Errorf("bookmark DELETE returned a body: %s", response.Body)
	}
	checkBookmarks(t, client, []string{"conformance-b1"})
}

func checkBookmarks(t *testing.T, client server, people []string) {
	t.Helper()
	catalog := decode[map[string][]string](t, get(t, client, "bookmarks/", nil))
	wantNamespaces := []string{"people", "families", "media", "events", "citations", "notes", "places", "sources", "repositories"}
	if len(catalog) != len(wantNamespaces) || !slices.Equal(catalog["people"], people) {
		t.Errorf("wrong bookmark catalog: %v", catalog)
	}
	for _, namespace := range wantNamespaces {
		if catalog[namespace] == nil || (namespace != "people" && len(catalog[namespace]) != 0) {
			t.Errorf("wrong bookmarks for %s: %v", namespace, catalog[namespace])
		}
	}
}

func failures(t *testing.T, client server) {
	create(t, client, "people", "Person", "conformance-duplicate", `{"handle":"conformance-duplicate","gramps_id":"I9301","gender":1}`)
	for _, tc := range []struct {
		name, method, path, body string
		status                   int
		want                     string
	}{
		{"duplicate handle", "POST", "people/", `{"handle":"conformance-duplicate","gender":0}`, 400,
			`{"error":{"code":400,"message":"Error while adding object"}}`},
		{"null record", "POST", "people/", "null", 400,
			`{"error":{"code":400,"message":"Empty object"}}`},
		{"wrong class", "POST", "people/", `{"handle":"conformance-error","_class":"Family"}`, 400,
			`{"error":{"code":400,"message":"Wrong object type"}}`},
		{"invalid field", "POST", "people/", `{"handle":"conformance-error","invented":1}`, 400,
			`{"error":{"code":400,"message":"Error while processing object: $: unknown Person keys: 'invented'"}}`},
		{"invalid query limit", "POST", "people/query/", `{"limit":0}`, 422,
			`{"error":{"code":422,"message":"json: limit: Must be greater than or equal to 1 and less than or equal to 1000.","messages":{"json":{"limit":["Must be greater than or equal to 1 and less than or equal to 1000."]}}}}`},
		{"structured query condition", "POST", "people/query/", `{"where":[{"column":"gramps_id","op":"eq","value":"I1"}]}`, 422,
			`{"error":{"code":422,"message":"json: where: Unknown field.","messages":{"json":{"where":["Unknown field."]}}}}`},
		{"unbound query value", "POST", "people/query/", `{"select":["handle"],"where_expr":"gramps_id in Env.IDS"}`, 422,
			`{"error":{"code":422,"message":"Invalid 'where_expr'","type":"invalid_query","messages":{"json":{"where_expr":["unknown Env value: Env.IDS (known: none)"]}}}}`},
		{"unknown history class", "GET", "transactions/history/objects/person/conformance-error", "", 422,
			`{"error":{"code":422,"message":"Unknown object class: person"}}`},
		{"unknown transaction", "GET", "transactions/history/999999", "", 404,
			`{"error":{"code":404,"message":"Transaction 999999 not found"}}`},
		{"missing bookmark target", "PUT", "bookmarks/people/conformance-error", "", 404,
			`{"error":{"code":404,"message":"Object does not exist"}}`},
		{"missing bookmark", "DELETE", "bookmarks/people/conformance-duplicate", "", 404,
			`{"error":{"code":404,"message":"Bookmark does not exist"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantError(t, client, tc.method, tc.path, tc.body, tc.status, tc.want)
		})
	}
	got := decode[resource.Object](t, get(t, client, "people/conformance-duplicate", nil))
	if got.Str("gramps_id") != "I9301" || got.Str("gender") != "1" {
		t.Errorf("rejected write changed the original record: %v", got)
	}
}

// Use HTTP directly here because gramps.Client reduces several error envelopes
// to the same APIError. Compare the entire JSON value independently of formatting.
func wantError(t *testing.T, client server, method, path, body string, status int, want string) {
	t.Helper()
	endpoint, err := client.writer.Client().URL(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, endpoint.String(), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Authorization", "Bearer "+client.access)
	httpClient := http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := httpClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode != status || err != nil || contentType != "application/json" {
		t.Errorf("%s %s: got HTTP %d, content type %q, body %s; want HTTP %d with application/json", method, path, response.StatusCode, response.Header.Get("Content-Type"), raw, status)
	}
	var expected, actual resource.Object
	if err := jsoninput.Decode([]byte(want), &expected); err != nil {
		t.Fatalf("invalid expected error body %s: %v", want, err)
	}
	if err := jsoninput.Decode(raw, &actual); err != nil || !reflect.DeepEqual(actual, expected) {
		t.Errorf("%s %s: error body = %s, want %s", method, path, raw, want)
	}
}

// Exercise the native validation boundary with the same unconventional and
// invalid payloads on both servers. The errors scenario checks response details.
func writeValidation(t *testing.T, client server) {
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"people/", `{"handle":"conformance-valid-person","gender":3,"complete":1,"birth_ref_index":-1.0,"primary_name":{"_class":"Invented","date":null},"lds_ord_list":[{"famc":""}]}`, 201},
		{"notes/", `{"handle":"n1","format":7}`, 201},
		{"events/", `{"handle":"e1","place":null,"date":{"year":"computed","modifier":6,"dateval":[]},"media_list":[{"ref":"m1","rect":0}]}`, 201},
		{"families/", `{"handle":"f1","father_handle":null,"mother_handle":false}`, 201},
		{"objects/", `[{"_class":"Note","handle":"n2","type":{"_class":"NoteType","string":"Research"}}]`, 201},
		{"people/", `{"handle":"conformance-invalid-person","primary_name":{"kept":1}}`, 400},
		{"people/", `{"handle":"conformance-invalid-person","profile":{}}`, 400},
		{"people/", `{"handle":"conformance-invalid-person","gender":"female"}`, 400},
		{"people/", `{"handle":"conformance-invalid-person","gender":4}`, 400},
		{"people/", `{"handle":"conformance-invalid-person","birth_ref_index":0.5}`, 400},
		{"people/", `{"handle":"conformance-invalid-person","primary_name":{"first_name":null}}`, 400},
		{"people/", `{"handle":"conformance-invalid-person","event_ref_list":[{"role":"Primary"}]}`, 400},
		{"citations/", `{"handle":"c1","confidence":-1}`, 400},
		{"events/", `{"handle":"e2","date":{"modifier":4,"dateval":[0,0,1880,false]}}`, 400},
		{"events/", `{"handle":"e2","type":{"string":"Birth"}}`, 500},
		{"objects/", `[{"_class":"person","handle":"conformance-invalid-person"}]`, 400},
		{"objects/", `[{"_class":"Person","handle":"conformance-invalid-person","primary_name":{"invented":1}}]`, 400},
	} {
		request := gramps.Request{Method: http.MethodPost, Path: tc.path, Body: []byte(tc.body)}
		response, err := client.writer.Do(t.Context(), request)
		var api *gramps.APIError
		switch {
		case err == nil && response.StatusCode == tc.status:
		case errors.As(err, &api) && api.StatusCode == tc.status:
		default:
			t.Errorf("POST %s with %s: got %v, %v; want HTTP %d", tc.path, tc.body, response, err, tc.status)
		}
	}
}
