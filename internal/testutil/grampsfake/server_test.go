package grampsfake_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsconformance"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestRecordWorkflowAndSnapshotOwnership(t *testing.T) {
	server := grampsfake.New(t)
	person := resource.Object{"handle": "p1", "gramps_id": "I0001", "note_list": []string{}, "future": resource.Object{"big": json.Number("9007199254740993")}}
	server.Seed(t, "people", person)
	server.SeedJSON(t, "notes", `{"handle":"old","gramps_id":"N0001"}`)
	person["future"] = nil
	before := server.Record(resource.People, "p1")
	after, _ := resource.Clone(before)
	note, err := write.Create(resource.Notes, resource.Object{
		"_class": "Note", "type": "Research", "text": resource.Object{"_class": "StyledText", "string": "\ttext\n", "tags": []any{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	after["note_list"] = []string{note.After.Str("handle")}
	execution, err := (write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))).Execute(context.Background(), []write.Step{
		note, {Type: resource.People, Before: before, After: after},
	})
	if err != nil || len(execution.Records) != 2 {
		t.Fatalf("record workflow failed: %v, %v", execution, err)
	}
	if execution.Records[0].Str("gramps_id") != "N0002" || execution.Records[0].Obj("text").Str("string") != "\ttext\n" || execution.Records[0].Obj("text")["_class"] != "StyledText" {
		t.Fatalf("created record lacks the server's native fields: %v", execution.Records[0])
	}
	execution.Records[1].Obj("future")["big"] = "changed"
	if stored := server.Record(resource.People, "p1"); stored.Obj("future").Str("big") != "9007199254740993" {
		t.Fatalf("snapshot aliased stored record: %v", stored)
	}
	requests := server.Requests()
	if len(requests) != 4 || requests[0].Path != "/api/people/p1" || requests[1].Method != "POST" || requests[2].Path != "/api/people/p1" || requests[3].Method != "PUT" {
		t.Fatalf("missing check/create or check/update: %v", requests)
	}
	requests[1].Body[0] = '!'
	requests[1].Query.Set("changed", "true")
	if got := server.Requests()[1]; !json.Valid(got.Body) || got.Query.Has("changed") {
		t.Fatal("request snapshots aliased the history")
	}
}

func TestConcurrentRecordsAndRequestInspection(t *testing.T) {
	server := grampsfake.New(t)
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			handle := fmt.Sprintf("p%d", i)
			server.Seed(t, "people", resource.Object{"handle": handle, "gramps_id": fmt.Sprintf("I%d", i)})
			if _, err := resource.Stored(context.Background(), server.Client(), resource.People, handle); err != nil {
				t.Error(err)
			}
			server.Records(resource.People)
			server.Record(resource.People, handle)
			server.Requests()
		})
	}
	wg.Wait()
	if len(server.Records(resource.People)) != 24 || len(server.Requests()) != 24 {
		t.Fatal("concurrent requests lost state or history")
	}
}

func TestUnsupportedFakeOperationsFail(t *testing.T) {
	server := grampsfake.New(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1"}`)
	for _, request := range []gramps.Request{
		{Method: "PATCH", Path: "people/p1"},
		{Method: "GET", Path: "metadata/researcher/"},
		{Method: "GET", Path: "transactions/history/", Query: url.Values{"invented": {"true"}}},
		{Method: "GET", Path: "people/", Query: url.Values{"profile": {"all"}}},
		{Method: "GET", Path: "people/", Query: url.Values{"rules": {`{"rules":[{"name":"MadeUp","values":["x"]}]}`}}},
		{Method: "PUT", Path: "people/p1", Body: []byte(`{"handle":"different"}`)},
	} {
		send := server.Client().Do
		if !gramps.SafeMethod(request.Method) {
			send = server.Writer().Do
		}
		if _, err := send(context.Background(), request); err == nil {
			t.Errorf("unsupported request succeeded: %s %s", request.Method, request.Path)
		}
	}
	if len(server.Records(resource.People)) != 1 || server.Record(resource.People, "p1").Str("gramps_id") != "I1" {
		t.Fatal("rejected operations mutated the stored record")
	}
}

func TestOverridesMetadataTokensAndFiles(t *testing.T) {
	server := grampsfake.New(t)
	server.SeedJSON(t, "media", `{"handle":"m1","gramps_id":"O1","mime":"image/png"}`)
	server.SeedFile(t, "m1", []byte("png bytes"))
	response, err := server.Client().Get(context.Background(), "metadata/", nil)
	var metadata resource.Object
	if err != nil || jsoninput.Decode(response.Body, &metadata) != nil || metadata.Obj("gramps_webapi").Str("version") != schema.OpenAPIVersion {
		t.Fatal("default metadata lacks the pinned API version", string(response.Body), err)
	}
	server.SetMetadata(resource.Object{"server": resource.Object{"ocr": true}})
	if response, err := server.Client().Get(context.Background(), "metadata/", nil); err != nil || string(response.Body) != `{"server":{"ocr":true}}`+"\n" {
		t.Fatal("metadata was not replaced", string(response.Body), err)
	}
	if response, err := server.Client().Get(context.Background(), "media/m1/file", nil); err != nil || string(response.Body) != "png bytes" {
		t.Fatal("seeded file not served", err)
	}
	var seen []string
	server.Override("GET /api/media/{handle}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		seen = append(seen, r.PathValue("handle"))
		next(w, r)
	})
	server.Override("GET /api/media/m1/file", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	if _, err := resource.Stored(context.Background(), server.Client(), resource.Media, "m1"); err != nil || len(seen) != 1 || seen[0] != "m1" {
		t.Fatal("override did not see path values or pass to the fake route", seen, err)
	}
	if _, err := server.Client().Get(context.Background(), "media/m1/file", nil); err == nil {
		t.Fatal("more specific override did not take precedence")
	}
	server.Override("GET /api/media/m1/file", nil)
	if _, err := server.Client().Get(context.Background(), "media/m1/file", nil); err != nil {
		t.Fatal("removed override still served", err)
	}
	client := server.WriterWith(gramps.Tokens{Access: "other"}).Client()
	if _, err := client.Get(context.Background(), "metadata/", nil); err == nil {
		t.Fatal("unknown token accepted")
	}
	server.AcceptTokens("other")
	if _, err := client.Get(context.Background(), "metadata/", nil); err != nil {
		t.Fatal("accepted token rejected", err)
	}
}

func TestWritePreservesExtensionsLearnedFromASeed(t *testing.T) {
	server := grampsfake.New(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","future":{"kept":1},"primary_name":{"first_name":"Ada","future":2}}`)
	_, err := server.Writer().Do(t.Context(), gramps.Request{Method: "PUT", Path: "people/p1", Body: []byte(`{"handle":"p1","future":{"changed":true},"primary_name":{"first_name":"Ada","future":3}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if stored := server.Record(resource.People, "p1"); stored.Obj("future")["changed"] != true || stored.Obj("primary_name").Str("future") != "3" {
		t.Fatal("write lost seeded extensions", stored)
	}
}

func TestNativeConformance(t *testing.T) {
	grampsconformance.Run(t, grampsfake.New(t).Writer(), grampsfake.Token)
}
