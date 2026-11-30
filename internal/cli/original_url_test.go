package cli

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestCitationOriginalURLPreservesDocumentLocatorAndMetadata(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Parish register"}`)
	url := "https://example.org/register/42?image=7&volume=2#page"
	out, _, err := execute(t, "", append(base, "citations", "create", "--set", "source_handle=S1", "--set", "page=Volume 2, page 12", "--original-url", url)...)
	if err != nil {
		t.Fatal(err)
	}
	var report resource.Object
	if err := jsoninput.Decode([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	result := report.Obj("result")
	stored := server.Record(resource.Citations, result.Str("handle"))
	if result.Str("original_url") != url || stored.Str("page") != "Volume 2, page 12" || stored.Str("source_handle") != "s1" || server.Record(resource.Sources, "s1").Str("title") != "Parish register" {
		t.Fatalf("URL changed title, locator or output: %s, %v", out, stored)
	}
	attrs := resource.List(stored["attribute_list"])
	attrs[0]["private"], attrs[0]["future"] = true, "keep"
	stored["attribute_list"] = append(stored["attribute_list"].([]any), map[string]any{"type": "Other", "value": "keep", "future": "other"})
	server.Seed(t, "citations", stored)
	next := "https://example.org/original"
	out, _, err = execute(t, "", append(base, "citations", "edit", result.Str("handle"), "--original-url", next)...)
	updated := server.Record(resource.Citations, result.Str("handle"))
	attrs = resource.List(updated["attribute_list"])
	if err != nil || attrs[0].Str("value") != next || attrs[0]["private"] != true || attrs[0].Str("future") != "keep" || attrs[1].Str("future") != "other" || !strings.Contains(out, `"original_url":"https://example.org/original"`) {
		t.Fatalf("URL update lost metadata or output: %s, %v, %v", out, updated, err)
	}
	start := len(server.Requests())
	if _, _, err := execute(t, "", append(base, "citations", "edit", result.Str("handle"), "--original-url", next)...); err != nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("repeated URL update sent a write: %v", err)
	}
	if _, _, err := execute(t, "", append(base, "citations", "edit", result.Str("handle"), "--original-url", "")...); err != nil || resource.List(server.Record(resource.Citations, result.Str("handle"))["attribute_list"])[0].Str("future") != "keep" {
		t.Fatalf("URL clear lost metadata: %v", err)
	}
}

func TestInvalidAndAmbiguousOriginalURLsDoNotWrite(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	for _, value := range []string{"relative/path", "file:///tmp/image.jpg", "https://user:password@example.org/image", "https://example.org/has space", "https://"} {
		if _, _, err := execute(t, "", append(base, "citations", "create", "--original-url", value)...); err == nil || len(server.Requests()) != 0 {
			t.Fatalf("invalid URL contacted server: %v", err)
		}
	}
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","attribute_list":[{"type":"Original URL","value":"https://example.org/a"},{"type":"Original URL","value":"https://example.org/b"}]}`)
	if _, _, err := execute(t, "", append(base, "citations", "edit", "C1", "--original-url", "https://example.org/c")...); err == nil || len(mutations(server.Requests())) != 0 {
		t.Fatalf("ambiguous URL attributes were overwritten: %v", err)
	}
}
