package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestSearchAllPreservesFiltersAndDifferentRecordTypes(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "test-token")
	var pages []string
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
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
	out, _, err = execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "search", "Register", "--type", "person,source", "--page-size", "1", "--limit", "1", "--jq", "[.count, .total]")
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
	const notice = "The unfiltered result reports complete: false, which --jq may hide. Read more with a larger --limit, --all or --page 2."
	out, diagnostics, err := execute(t, "", append(base, "history", "list", "--limit", "2", "--jq", "[.count, .total]")...)
	if err != nil || out != "[2,3]\n" || server.LatestTransaction() == "" || !strings.Contains(diagnostics, notice) {
		t.Fatal("history list limit or its incomplete notice", out, diagnostics, err)
	}
	for _, tc := range []struct {
		filter, out string
		code        int
	}{{"false", "false\n", 1}, {"empty", "", 4}} {
		out, diagnostics, err := execute(t, "", append(base, "history", "list", "--limit", "2", "--jq", tc.filter, "-e")...)
		if ExitCode(err) != tc.code || out != tc.out || !strings.Contains(diagnostics, notice) {
			t.Fatalf("history list with --jq %s -e: stdout %q, stderr %q, exit %d", tc.filter, out, diagnostics, ExitCode(err))
		}
	}
	if _, diagnostics, err = execute(t, "", append(base, "history", "list", "--all", "--jq", ".count")...); err != nil || diagnostics != "" {
		t.Fatal("a complete filtered result printed a notice", diagnostics, err)
	}
}

func TestRecordListsAllHaveStructuredCompletenessAndSupportJQ(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Same","reporef_list":[{"_class":"RepoRef","ref":"r1","call_number":"A 12","media_type":"Book","future":9007199254740993}]}`)
	server.Seed(t, "sources", resource.Object{"handle": "s2", "gramps_id": "S2", "title": "Same"}, resource.Object{"handle": "s3", "gramps_id": "S3", "title": "Third"})
	out, _, err := execute(t, "", append(base, "sources", "list", "--page-size", "2")...)
	var page resource.Page[resource.Object]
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
	page = resource.Page[resource.Object]{}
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
	out, _, err = execute(t, "", append(base, "tasks", "list", "--all")...)
	if err != nil || !strings.Contains(out, `"records":[]`) {
		t.Fatalf("empty task list did not retain an array: %s, %v", out, err)
	}
}

// TestPagingFlagsShareOneStopRule reads one page by default, pages until
// --limit records or the end and refuses paging no read can follow.
func TestPagingFlagsShareOneStopRule(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	for i := 1; i <= 3; i++ {
		server.Seed(t, "sources", resource.Object{"handle": fmt.Sprintf("s%d", i), "gramps_id": fmt.Sprintf("S%d", i)})
	}
	for _, args := range [][]string{{"--all", "--page", "2"}, {"--all", "--limit", "2"}, {"--query", "page=2"}} {
		if _, _, err := execute(t, "", append(append(base, "sources", "list"), args...)...); err == nil || len(server.Requests()) != 0 {
			t.Fatalf("conflicting paging %v sent a request: %v", args, err)
		}
	}
	for _, test := range []struct{ args, want string }{
		{"--page-size 2", `[2,3,false,2,["S1","S2"]]`},
		{"--page-size 2 --limit 3", `[3,3,true,null,["S1","S2","S3"]]`},
		{"--limit 2", `[2,3,false,2,["S1","S2"]]`},
		{"--page 3 --limit 5", `[0,3,false,null,[]]`},
	} {
		args := append(append(slices.Clone(base), "sources", "list", "--jq", "[.count, .total, .complete, .next_page, (.records | map(.gramps_id))]"), strings.Fields(test.args)...)
		if out, _, err := execute(t, "", args...); err != nil || out != test.want+"\n" {
			t.Fatalf("sources list %s: %s, %v", test.args, out, err)
		}
	}
}
