package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestReadManyAuthoritativeBacklinksSurviveProjectionAndLimits(t *testing.T) {
	t.Parallel()
	for _, refs := range [][]string{{"handle:s2", "handle:s1", "handle:s2"}, {"S2", "S1", "S2"}, {"S2", "S1", "S3"}} {
		fake, base := recordServer(t)
		fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"First"}`)
		fake.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Second"}`)
		fake.SeedJSON(t, "sources", `{"handle":"s3","gramps_id":"S3","title":"Third"}`)
		fake.SeedJSON(t, "citations", `{"handle":"c","source_handle":"s2"}`)
		args := append([]string{"sources", "get"}, refs...)
		result := executeImport(t, base, append(args, "--backlinks", "--keys", "title")...)
		records := resource.List(result["records"])
		links := records[0].Obj("backlinks")
		if result["complete"] != true || result.Str("total") != "3" || links == nil || len(links["citation"].([]any)) != 1 || records[1].Obj("backlinks") == nil || len(records[1].Obj("backlinks")) != 0 {
			t.Fatal("ordered backlinks or collection completeness lost", result)
		}
		result = executeImport(t, base, append(args, "--backlinks", "--keys", "title", "--limit", "1")...)
		if result["complete"] != false || result.Str("total") != "3" || len(resource.List(result["records"])) != 1 || resource.List(result["records"])[0].Obj("backlinks") == nil {
			t.Fatal("bounded backlink read lost metadata", result)
		}
		for _, request := range commandRequests(fake.Requests()) {
			if request.Path != "/api/sources/query/" && request.Query.Get("backlinks") != "true" {
				t.Fatal("full record read omitted native backlink request", request)
			}
		}
	}
}

func TestReadManyRefusesMissingOrMalformedBacklinksWithoutOutput(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	for _, metadata := range []string{"", `,"backlinks":null`, `,"backlinks":{"person":"p"}`, `,"backlinks":{"person":[42]}`} {
		server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Total-Count", "1")
			testcheck.Check(t).Result(fmt.Fprintf(w, `[{"handle":"s","gramps_id":"S1"%s}]`, metadata))
		}))
		out, _, err := execute(t, "", append(base, "--url", server.URL, "sources", "get", "handle:s", "handle:s", "--backlinks")...)
		server.Close()
		if err == nil || out != "" || !strings.Contains(err.Error(), "backlink") {
			t.Fatal("invalid backlinks appeared authoritative", metadata, out, err)
		}
	}
}

func TestReadManyIDQueryKeepsOrderAndFailsWithoutPartialOutput(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for i := range 4 {
		fake.Seed(t, "sources", resource.Object{"handle": fmt.Sprintf("source-%d", i), "gramps_id": fmt.Sprintf("S%d", i), "title": fmt.Sprintf("Title %d", i)})
	}
	result := executeImport(t, base, "sources", "get", "id:S3", "S1", "S0", "id:S3")
	records := resource.List(result["records"])
	if len(records) != 4 || records[0].Str("title") != "Title 3" || records[1].Str("title") != "Title 1" || records[2].Str("title") != "Title 0" || records[3].Str("title") != "Title 3" {
		t.Fatal("ID batch changed ordered/repeated output", result)
	}
	if out, _, err := execute(t, "", append(base, "sources", "get", "S0", "S1", "id:missing")...); err == nil || out != "" || !resource.IsNotFound(err) {
		t.Fatal("missing ID produced partial output", out, err)
	}
}

func TestReadManyBatchesHandlesPreservesOrderAndFailsWithoutPartialOutput(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"First"}`)
	fake.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Second"}`)
	result := executeImport(t, base, "sources", "get", "handle:s2", "handle:s1", "handle:s2")
	records := resource.List(result["records"])
	if len(records) != 3 || records[0].Str("title") != "Second" || records[1].Str("title") != "First" || result["complete"] != true {
		t.Fatal(result)
	}
	batches := 0
	for _, request := range fake.Requests() {
		if request.Query.Has("handles") {
			batches++
		}
		if request.Query.Has("gramps_id") {
			t.Fatal("known handle used ID lookup", request)
		}
	}
	if batches != 1 {
		t.Fatal("handles not batched", batches)
	}
	fake.SeedJSON(t, "citations", `{"handle":"native-citation-handle","gramps_id":"C1","source_handle":"s2"}`)
	text := commandText(t, base, []string{"sources", "get", "S2", "S1", "S2", "--limit", "2", "--backlinks"},
		"Records (2)", "S1", "S2", "2 of 3 records, incomplete", "citation (1)")
	if strings.Index(text, "Second") > strings.Index(text, "First") || strings.Contains(text, "native-citation-handle") {
		t.Fatal("stored record table lost input order or revealed handles", text)
	}
	out, _, err := execute(t, "", append(base, "sources", "get", "handle:s1", "handle:missing")...)
	if err == nil || out != "" || !strings.Contains(err.Error(), "omitted") {
		t.Fatal("missing reference emitted partial output", out, err)
	}
}

func TestDirectHandleAndExplicitHexadecimalID(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	hex := "abcdef1234567890abcdef1234567890"
	fake.SeedJSON(t, "sources", `{"handle":"abcdef1234567890abcdef1234567890","gramps_id":"S1","title":"By handle"}`)
	fake.SeedJSON(t, "sources", `{"handle":"other","gramps_id":"abcdef1234567890abcdef1234567890","title":"By ID"}`)
	result := executeImport(t, base, "sources", "get", hex)
	if result.Str("title") != "By handle" {
		t.Fatal(result)
	}
	for _, request := range fake.Requests() {
		if request.Query.Has("gramps_id") {
			t.Fatal("native handle probed as ID")
		}
	}
	result = executeImport(t, base, "sources", "get", "id:"+hex)
	if result.Str("title") != "By ID" {
		t.Fatal(result)
	}
}

func TestReadManySeparatesCollidingIDsAndHandlesInEitherOrder(t *testing.T) {
	t.Parallel()
	for _, refs := range [][]string{{"handle:shared", "id:shared", "shared"}, {"id:shared", "handle:shared", "shared"}} {
		fake, base := recordServer(t)
		fake.SeedJSON(t, "sources", `{"handle":"shared","gramps_id":"S1","title":"Handle owner"}`)
		fake.SeedJSON(t, "sources", `{"handle":"other","gramps_id":"shared","title":"ID owner"}`)
		result := executeImport(t, base, append([]string{"sources", "get"}, refs...)...)
		records := resource.List(result["records"])
		if len(records) != len(refs) {
			t.Fatal("multi-read omitted namespace owners", refs, result)
		}
		for i, record := range records {
			want := "ID owner"
			if refs[i] == "handle:shared" {
				want = "Handle owner"
			}
			if record.Str("title") != want {
				t.Fatal("multi-read returned wrong namespace owner", refs, result)
			}
		}
	}
}

func TestUnresolvedExplicitIDStopsMutationWithoutHandleFallback(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"missing-id","gramps_id":"S1","title":"Keep"}`)
	fake.SeedJSON(t, "citations", `{"handle":"existing","gramps_id":"C1"}`)
	for _, args := range [][]string{{"sources", "edit", "id:missing-id", "--title", "Wrong owner"}, {"citations", "create", "--source", "id:missing-id", "--page", "12"}, {"sources", "get", "handle:missing-id", "id:missing-id"}} {
		out, _, err := execute(t, "", append(base, args...)...)
		if err == nil || out != "" || !strings.Contains(err.Error(), "Gramps ID") {
			t.Fatal("unresolved ID emitted success or output", out, err)
		}
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" || request.Path == "/api/sources/missing-id" {
			t.Fatal("unresolved ID caused a write or handle fallback", request)
		}
	}
	if fake.Record(resource.Sources, "missing-id").Str("title") != "Keep" {
		t.Fatal("unresolved ID changed the handle owner")
	}
}
