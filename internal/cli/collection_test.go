package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestSearchAllPreservesFiltersAndDifferentRecordTypes(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "test-token")
	var pages []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		pages = append(pages, query.Get("page"))
		if query.Get("query") != "Register" || query.Get("type") != "person,source" || query.Get("profile") != "self" {
			t.Errorf("search filters lost: %v", query)
		}
		w.Header().Set("X-Total-Count", "2")
		if query.Get("page") == "1" {
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"same","object_type":"person","object":{"handle":"same","gramps_id":"I1","profile":{"name_display":"Maria"}}}]`))
		} else {
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"same","object_type":"source","object":{"handle":"same","gramps_id":"S1","title":"Register"}}]`))
		}
	}))
	defer server.Close()
	out, _, err := execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "search", "Register", "--type", "person,source", "--all", "--page-size", "1", "--jq", ".records[] | [.type, .name // .title]")
	if err != nil || out != "[\"person\",\"Maria\"]\n[\"source\",\"Register\"]\n" || len(pages) != 2 {
		t.Fatalf("exhaustive search lost types/pages: %s, %v, %v", out, pages, err)
	}
	pages = nil
	out, _, err = execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "search", "Register", "--type", "person,source", "--all", "--page-size", "1", "--limit", "1", "--jq", "[.count, .total]")
	if err != nil || out != "[1,2]\n" || len(pages) != 1 {
		t.Fatalf("search limit read past its bound: %s, %v, %v", out, pages, err)
	}
}

func TestHistoryListLimitKeepsTheTotal(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	for _, text := range []string{"First", "Second", "Third"} {
		if _, _, err := execute(t, "", append(base, "notes", "create", "--text", text)...); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := execute(t, "", append(base, "history", "list", "--limit", "2", "--jq", "[.count, .total]")...)
	if err != nil || out != "[2,3]\n" || server.LatestTransaction() == "" {
		t.Fatal("history list limit", out, err)
	}
}

func TestRecordListsAllHaveStructuredCompletenessAndSupportJQ(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Same","reporef_list":[{"_class":"RepoRef","ref":"r1","call_number":"A 12","media_type":"Book","future":9007199254740993}]}`)
	server.Seed(t, "sources", resource.Object{"handle": "s2", "gramps_id": "S2", "title": "Same"}, resource.Object{"handle": "s3", "gramps_id": "S3", "title": "Third"})
	out, _, err := execute(t, "", append(base, "sources", "list", "--page-size", "2")...)
	var page output.Collection
	if decodeErr := jsoninput.Decode([]byte(out), &page); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if err != nil || page.Count != 2 || len(page.Records) != 2 || page.Total == nil || *page.Total != 3 || page.Complete || page.NextPage == nil || *page.NextPage != 2 {
		t.Fatalf("single page concealed truncation: %s, %v", out, err)
	}
	if refs := resource.List(page.Records[0]["repositories"]); len(refs) != 1 || refs[0].Str("call_number") != "A 12" || refs[0].Str("future") != "9007199254740993" {
		t.Fatal("summary lost nested metadata or numeric precision", out)
	}
	out, _, err = execute(t, "", append(base, "sources", "list", "--all", "--page-size", "2", "--keys", "title")...)
	page = output.Collection{}
	if decodeErr := jsoninput.Decode([]byte(out), &page); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	records := page.Records
	if err != nil || page.Count != 3 || !page.Complete || page.Page != nil || page.NextPage != nil || len(records) != 3 || len(records[0]) != 1 {
		t.Fatalf("exhaustive projection was truncated or leaked handles: %s, %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "sources", "list", "--all", "--page-size", "1", "--result", "record", "--jq", ".records[] | .gramps_id")...)
	if err != nil || out != "\"S1\"\n\"S2\"\n\"S3\"\n" {
		t.Fatalf("--all/filter/raw lost result pages: %s, %v", out, err)
	}
	start := len(server.Requests())
	if _, _, err := execute(t, "", append(base, "sources", "list", "--all", "--page", "2")...); err == nil || !strings.Contains(err.Error(), "page 1") || len(server.Requests()) != start {
		t.Fatalf("conflicting --all/page sent a request: %v", err)
	}
	out, _, err = execute(t, "", append(base, "tasks", "list", "--all")...)
	if err != nil || !strings.Contains(out, `"records":[]`) {
		t.Fatalf("empty task list did not retain an array: %s, %v", out, err)
	}
}
