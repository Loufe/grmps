package cli

import (
	"fmt"
	"io"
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
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestTypedQueryFlagsOverrideInputWithoutWriteLock(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	requests := 0
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		body, _ := io.ReadAll(r.Body)
		var query resource.StructuredQuery
		if err := jsoninput.DecodeStrict(body, &query); err != nil {
			t.Error(err)
			return
		}
		if query.Limit != 1 || query.Count || query.After != "cursor" || !slices.Equal(query.OrderBy, []string{"-surname"}) || !slices.Equal(query.Select, []string{"handle"}) || query.WhereExpr == nil || *query.WhereExpr != "change > Env.CHANGED" || !strings.Contains(string(body), `"env":{"CHANGED":9007199254740993}`) {
			t.Error("flag overrides changed", string(body))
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
	input := `{"select":["gramps_id"],"where_expr":"gender == 1","env":{"CHANGED":9007199254740993},"order_by":["surname"],"limit":5,"count":true,"after":"old"}`
	out, _, err := execute(t, input, "--url", server.URL, "--config", config, "--lock-timeout", "0", "people", "query", "--input", "@-", "--select", "handle", "--page-size", "1", "--count=false", "--after", "cursor", "--order-by=-surname", "--where-expr", "change > Env.CHANGED")
	var result resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result["complete"] != false || result["exhausted"] != true || result["total"] != nil || requests != 1 {
		t.Fatal("typed read query failed", out, err, requests)
	}
	if _, _, err := execute(t, "", "--url", server.URL, "--config", config, "people", "query", "--limit", "-1"); err == nil || requests != 1 {
		t.Fatal("invalid query limit accepted", err, requests)
	}
}

// TestQueryRejectsUndecodableInputBeforeHTTP refuses input the query body
// cannot carry, the removed structured conditions included.
func TestQueryRejectsUndecodableInputBeforeHTTP(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	base = append(base, "people", "query", "--input")
	for _, input := range []string{`null`, `[]`, `{} {}`, `{"unknown":true}`, `{"where":[]}`, `{"limit":null}`, `{"select":[{"json_path":["gramps_id"]}]}`, `{"env":{"N":01}}`} {
		if _, _, err := execute(t, "", append(slices.Clone(base), input)...); ExitCode(err) != ExitUsage {
			t.Error("undecodable query accepted", input, err)
		}
	}
	if len(server.Requests()) != 0 {
		t.Fatal("undecodable query input sent HTTP requests", len(server.Requests()))
	}
}

// TestQueryGrammarIsLeftToTheServer sends queries the server checks and maps
// its 422 to invalid input.
func TestQueryGrammarIsLeftToTheServer(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, args := range [][]string{{"--input", `{"limit":0}`}, {"--input", `{"limit":1001}`}, {"--select", "handle", "--where-expr", "gramps_id in Env.IDS"}} {
		start := len(commandRequests(fake.Requests()))
		_, _, err := execute(t, "", append(slices.Clone(base), append([]string{"people", "query", "--count=false"}, args...)...)...)
		if ExitCode(err) != ExitUsage || len(commandRequests(fake.Requests())) != start+1 || args[0] == "--select" && !strings.Contains(err.Error(), "unknown Env value: Env.IDS") {
			t.Fatal("server query rejection lost its input category or message", args, err, fake.Requests()[start:])
		}
	}
}
