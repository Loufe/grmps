package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestSourceAndRepositoryDetailsBatchAndRaw(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "repositories", `{"handle":"r1","gramps_id":"R1","name":"Diocesan archive","type":"Archive","urls":[{"path":"https://example.org/archive","description":"Catalogue","type":"Web Home"}],"address_list":[],"future":9007199254740993}`)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Baptism register","author":"Parish","pubinfo":"Sampletown, 1880–1885","abbrev":"Baptisms","reporef_list":[{"ref":"r1","call_number":"A 12","media_type":"Book"},{"ref":"r1","call_number":"Microfilm 7","media_type":"Microfilm"}],"future":9007199254740993}`)
	out, _, err := execute(t, "", append(base, "sources", "show", "S1")...)
	if err != nil || !strings.Contains(out, "Diocesan archive") || !strings.Contains(out, "A 12") || !strings.Contains(out, "Microfilm 7") || !strings.Contains(out, "Sampletown") || !strings.Contains(out, "https://example.org/archive") {
		t.Fatalf("source details: %s %v", out, err)
	}
	batches := 0
	for _, request := range server.Requests() {
		if request.Path == "/api/repositories/" && request.Query.Get("handles") == "r1" {
			batches++
		}
	}
	if batches != 1 {
		t.Fatalf("duplicate repository caused %d batch requests", batches)
	}
	out, _, err = execute(t, "", append(base, "sources", "show", "S1", "--result", "record")...)
	if err != nil || !strings.Contains(out, "9007199254740993") {
		t.Fatal(out, err)
	}
	lookup := resource.NewLookup(server.Client())
	if err := lookup.Batch(context.Background(), resource.Repositories, []string{"missing"}); err == nil {
		t.Fatal("missing repository silently omitted")
	}
}
