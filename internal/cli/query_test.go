package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestTypedQueryFlagsOverrideInputWithoutWriteLock(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		body, _ := io.ReadAll(r.Body)
		var query resource.StructuredQuery
		if err := jsoninput.Decode(body, &query); err != nil {
			t.Error(err)
			return
		}
		if query.Limit != 1 || query.Count || query.After != "cursor" || query.OrderBy[0].Direction != "desc" || query.Select[0] != "handle" || len(query.Where) != 1 {
			t.Error("flag overrides changed", query)
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"items":[{"handle":"h1"}],"next_after":null}`))
	}))
	defer server.Close()
	config := filepath.Join(t.TempDir(), "absent.json")
	release, err := lock.Write(t.Context(), testSharedWriteLockPath(t), lock.Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	out, _, err := execute(t, `{"select":["gramps_id"],"limit":5,"count":true,"after":"old"}`, "--url", server.URL, "--config", config, "--lock-timeout", "0", "people", "query", "--input", "@-", "--select", "handle", "--page-size", "1", "--count=false", "--after", "cursor", "--order-by=-surname", "--where", `[{"column":"gender","op":"eq","value":0}]`)
	var result resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result["complete"] != false || result["exhausted"] != true || result["total"] != nil || requests != 1 {
		t.Fatal("typed read query failed", out, err, requests)
	}
	for _, flags := range [][]string{{"--limit", "-1"}, {"--where", `[{"column":"gender","op":"eq","value":0}]`, "--where-expr", "True"}} {
		if _, _, err := execute(t, "", append([]string{"--url", server.URL, "--config", config, "people", "query"}, flags...)...); err == nil {
			t.Fatal("invalid query flags accepted", flags)
		}
	}
	if requests != 1 {
		t.Fatal("invalid query sent HTTP requests", requests)
	}
}

func TestQueryConditionFlagsReplaceInputMode(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, input string
		flags       []string
		wantExpr    *string
		wantValue   string
		wantCount   int
	}{
		{"array replaces expression", `{"where_expr":"gender == 1"}`, []string{"--where", `[{"column":"gender","op":"eq","value":0}]`}, nil, "0", 1},
		{"empty array clears expression", `{"where_expr":"gender == 1"}`, []string{"--where", `[]`}, nil, "", 0},
		{"empty array clears array", `{"where":[{"column":"gender","op":"eq","value":1}]}`, []string{"--where", `[]`}, nil, "", 0},
		{"expression replaces array", `{"where":[{"column":"gender","op":"eq","value":1}]}`, []string{"--where-expr", "gender == 0"}, new("gender == 0"), "", 0},
		{"exact numeric literal", `{"where_expr":"gender == 1"}`, []string{"--where", `[{"column":"change","op":"eq","value":9007199254740993}]`}, nil, "9007199254740993", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", "token")
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != "POST" || r.URL.Path != "/api/people/query/" {
					t.Error("unexpected query request", r.Method, r.URL.Path)
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				var query resource.StructuredQuery
				if err := jsoninput.DecodeStrict(body, &query); err != nil {
					t.Error(err)
				}
				if test.wantExpr == nil {
					if query.WhereExpr != nil || len(query.Where) != test.wantCount || test.wantCount > 0 && query.Where[0].Str("value") != test.wantValue {
						t.Error("array flag retained input expression or lost its exact condition", query)
					}
				} else if query.Where != nil || query.WhereExpr == nil || *query.WhereExpr != *test.wantExpr {
					t.Error("expression flag retained input array", query)
				}
				testcheck.Check(t).Result(fmt.Fprint(w, `{"items":[],"next_after":null}`))
			}))
			defer server.Close()
			args := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "people", "query", "--input", test.input, "--count=false"}
			out, _, err := execute(t, "", append(args, test.flags...)...)
			if err != nil || requests.Load() != 1 || !strings.Contains(out, `"complete":true`) {
				t.Fatal("condition mode override failed", out, err, requests.Load())
			}
		})
	}
}

func TestQueryRejectsInvalidConditionsBeforeHTTP(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	base = append(base, "people", "query")
	for _, flags := range [][]string{
		{"--where", `[] {}`}, {"--where", `[] trailing`}, {"--where", `null`}, {"--where", `{}`},
		{"--where", `[{"column":"change","op":"eq","value":01}]`},
		{"--where", `[]`, "--where-expr", "True"},
	} {
		if _, _, err := execute(t, "", append(slices.Clone(base), flags...)...); err == nil {
			t.Error("invalid conditions accepted", flags)
		}
	}
	if len(server.Requests()) != 0 {
		t.Fatal("invalid condition input sent HTTP requests", len(server.Requests()))
	}
}

// TestQueryGrammarIsLeftToTheServer sends conditions the server checks and
// maps its 422 to invalid input.
func TestQueryGrammarIsLeftToTheServer(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, input := range []string{`{"limit":0,"where":[{"column":"gramps_id","op":"in","value":["I1"]}]}`, `{"limit":1001,"where":[{"column":"gramps_id","op":"in","value":["I1"]}]}`} {
		start := len(fake.Requests())
		_, _, err := execute(t, "", append(slices.Clone(base), "people", "query", "--count=false", "--input", input)...)
		if ExitCode(err) != ExitUsage || len(fake.Requests()) != start+1 {
			t.Fatal("server query rejection lost its input category", input, err, fake.Requests()[start:])
		}
	}
}
