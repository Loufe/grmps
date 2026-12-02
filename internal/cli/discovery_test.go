package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNativeFilterConveniencesAndTextCompleteness(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "tags", `{"handle":"tag1","name":"Research"}`)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register","tag_list":["tag1"]}`)
	server.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Other","tag_list":[]}`)
	for _, args := range [][]string{{"--tag", "Research"}, {"--filter-rules", `{"function":"and","rules":[{"name":"HasTag","values":["Research"]}]}`}} {
		command := append(slices.Clone(base), "sources", "list", "--all", "--format", "text")
		out, _, err := execute(t, "", append(command, args...)...)
		if err != nil || !strings.Contains(out, "Register") || strings.Contains(out, "Other") || strings.Contains(out, "incomplete") {
			t.Fatal(out, err)
		}
	}
	// Nested sub-filters, namespace bridges and rules without values are the
	// server's to check; the fake rejects them after receiving them unchanged.
	nested := `{"rules":[{"namespace":"Event","rules":[{"name":"HasTag"}]}],"unknown":9007199254740993}`
	if _, _, err := execute(t, "", append(append(base, "sources", "list"), "--filter-rules", nested)...); err == nil {
		t.Fatal("fake accepted an unsupported filter")
	}
	requests := server.Requests()
	if got := requests[len(requests)-1].Query.Get("rules"); got != nested {
		t.Fatalf("inline filter changed before sending: %s", got)
	}
	server.Override("GET /api/sources/{$}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.URL.Query().Get("rules") == "" {
			next(w, r)
			return
		}
		http.Error(w, `{"code":404,"status":"Not Found"}`, http.StatusNotFound)
	})
	if _, _, err := execute(t, "", append(append(base, "sources", "list"), "--filter-rules", `{"rules":[{"name":"MadeUp"}]}`)...); err == nil || !strings.Contains(err.Error(), "inspect with grmps filters rules sources") {
		t.Fatal("unknown rule was not explained", err)
	}
	start := len(server.Requests())
	for _, flags := range [][]string{{"--filter-rules", `[]`}, {"--filter-rules", `{`}, {"--filter-rules", `{"rules":[]`}, {"--format", "xml"}, {"--format", "text", "--pretty"}} {
		if _, _, err := execute(t, "", append(append(base, "sources", "list"), flags...)...); err == nil || ExitCode(err) != ExitUsage || len(server.Requests()) != start {
			t.Fatal("invalid input contacted server or was not a usage error", flags, ExitCode(err), err)
		}
	}
}

func TestSavedFilterAndTypeDiscovery(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "fake")
	srv := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("discovery attempted mutation")
		}
		switch r.URL.Path {
		case "/api/filters/people":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"filters":[{"name":"Research people","comment":"Open questions","function":"and","invert":true,"rules":[{"name":"HasTag","values":["Research"]}]}],"rules":[{"rule":"HasTag","name":"Objects with tag","labels":["Tag:"],"description":"Match tags","unknown":9007199254740993}]}`))
		case "/api/filters/people/Research people":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Research people","rules":[{"name":"HasTag","values":["Research"]}]}`))
		case "/api/types/default/event_types":
			if r.URL.Query().Get("locale") != "true" {
				t.Error("locale flag omitted")
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `["Birth","Death"]`))
		case "/api/types/custom/event_types":
			testcheck.Check(t).Result(fmt.Fprint(w, `["Residence registration"]`))
		case "/api/types/default/event_types/map":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"Birth":12}`))
		default:
			http.Error(w, "unexpected", 500)
		}
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json")}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"filters list", []string{"filters", "list", "people"}, `{"namespace":"people","filters":[{"name":"Research people","comment":"Open questions","function":"and","invert":true,"rule_count":1}]}`},
		{"filters get", []string{"filters", "get", "person", "Research people"}, `{"name":"Research people","rules":[{"name":"HasTag","values":["Research"]}]}`},
		{"filters rules", []string{"filters", "rules", "Person"}, `{"namespace":"people","rules":[{"rule":"HasTag","name":"Objects with tag","labels":["Tag:"],"description":"Match tags","unknown":9007199254740993}]}`},
		{"types list", []string{"types", "list", "event_types", "--localized"}, `{"default":["Birth","Death"],"custom":["Residence registration"]}`},
		{"types map", []string{"types", "map", "event_types"}, `{"Birth":12}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, diagnostics, err := execute(t, "", append(base, tc.args...)...)
			if err != nil || diagnostics != "" {
				t.Fatal(tc.args, diagnostics, err)
			}
			var got, want any
			if err := jsoninput.Decode([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if err := jsoninput.Decode([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("discovery result differs: got %s, want %s", out, tc.want)
			}
		})
	}
}
