package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestNativeKinshipNamesAncestorsUnknownFieldsAndBounds(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"multiple", "unrelated", "closest", "no expansion", "malformed", "unsupported", "invalid depth", "invalid locale"} {
		t.Run(mode, func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", "token")
			calls := []string{}
			server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				serveKinshipFixture(t, mode, w, r)
			}))
			defer server.Close()
			args := []string{"--url", server.URL, "people", "kinship", "I1", "I2", "--depth", "20", "--locale", "en", "--result", "record"}
			if mode == "closest" {
				args = append(args, "--all=false")
			}
			if mode == "no expansion" {
				args = append(args, "--ancestors=false")
			}
			if mode == "invalid depth" {
				args = append(args, "--depth", "1")
			}
			if mode == "invalid locale" {
				args = append(args, "--locale", "invalid-language-code")
			}
			out, _, err := execute(t, "", args...)
			if strings.HasPrefix(mode, "invalid") {
				field := map[string]string{"invalid depth": "query.depth: ", "invalid locale": "query.locale: "}[mode]
				if ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), field) {
					t.Fatal("server bounds lost their field or classification", err, calls)
				}
				return
			}
			if mode == "malformed" || mode == "unsupported" {
				if err == nil {
					t.Fatal("bad native result succeeded", out)
				}
				return
			}
			if err != nil {
				t.Fatal(err, out)
			}
			var result resource.Object
			if err := jsoninput.Decode([]byte(out), &result); err != nil {
				t.Fatal(err)
			}
			if mode == "unrelated" {
				if result["found"] != false || result.Str("count") != "0" {
					t.Fatal("native sentinel treated as a relationship", result)
				}
				return
			}
			if result.Obj("closest").Str("future") != "9007199254740993" {
				t.Fatal("native data lost", result)
			}
			if mode == "closest" {
				if len(calls) != 3 {
					t.Fatal("closest calculation requested all/ancestors", calls)
				}
				return
			}
			if result.Str("count") != "2" || resource.List(result["relationships"])[0].Str("future") != "9007199254740993" {
				t.Fatal("native relationships lost", result)
			}
			if mode == "no expansion" {
				if len(calls) != 4 {
					t.Fatal("unrequested ancestor reads", calls)
				}
				return
			}
			ancestors := resource.List(result["common_ancestors"])
			if len(ancestors) != 1 || ancestors[0].Str("future") != "9007199254740993" {
				t.Fatal("ancestor detail or deduplication lost", result)
			}
		})
	}
}

func serveKinshipFixture(t *testing.T, mode string, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Method != "GET" {
		t.Errorf("kinship wrote %s", r.Method)
	}
	var err error
	switch r.URL.Path {
	case "/api/people/":
		switch r.URL.Query().Get("gramps_id") {
		case "I1":
			_, err = fmt.Fprint(w, `[{"handle":"first","gramps_id":"I1","primary_name":{"first_name":"First"}}]`)
		case "I2":
			_, err = fmt.Fprint(w, `[{"handle":"second","gramps_id":"I2","primary_name":{"first_name":"Second"}}]`)
		default:
			if r.URL.Query().Get("handles") != "ancestor" {
				t.Error("ancestors weren't batched", r.URL.Query())
			}
			w.Header().Set("X-Total-Count", "1")
			_, err = fmt.Fprint(w, `[{"handle":"ancestor","gramps_id":"I3","primary_name":{"first_name":"Ancestor"},"future":9007199254740993}]`)
		}
	case "/api/relations/first/second", "/api/relations/first/second/all":
		if strings.HasPrefix(mode, "invalid") {
			// The server's argument parser reports its Range and Length checks.
			field, reason := "depth", "Must be greater than or equal to 2."
			if mode == "invalid locale" {
				field, reason = "locale", "Length must be between 1 and 5."
			}
			w.WriteHeader(422)
			_, err = fmt.Fprintf(w, `{"error":{"code":422,"message":"query: %[1]s: %[2]s","messages":{"query":{%[1]q:[%[2]q]}}}}`, field, reason)
			break
		}
		if r.URL.Query().Get("depth") != "20" || r.URL.Query().Get("locale") != "en" {
			t.Error("native options ignored", r.URL.Query())
		}
		if mode == "unsupported" {
			w.WriteHeader(404)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/all"):
			switch mode {
			case "unrelated":
				_, err = fmt.Fprint(w, `[{}]`)
			case "malformed":
				_, err = fmt.Fprint(w, `[{"relationship_string":"cousin","common_ancestors":[null]}]`)
			default:
				_, err = fmt.Fprint(w, `[{"relationship_string":"first cousin","common_ancestors":["ancestor"],"future":9007199254740993},{"relationship_string":"second cousin","common_ancestors":["ancestor"]}]`)
			}
		case mode == "unrelated":
			_, err = fmt.Fprint(w, `{"relationship_string":"","distance_common_origin":-1,"distance_common_other":-1}`)
		default:
			_, err = fmt.Fprint(w, `{"relationship_string":"first cousin","distance_common_origin":2,"distance_common_other":2,"future":9007199254740993}`)
		}
	default:
		t.Error("unexpected kinship endpoint", r.URL.Path)
		w.WriteHeader(500)
	}
	if err != nil {
		t.Error(err)
	}
}

func TestKinshipTextNamesPeopleAndAncestors(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.Override("GET /api/people/{$}", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		serveKinshipFixture(t, "multiple", w, r)
	})
	for _, path := range []string{"/api/relations/first/second", "/api/relations/first/second/all"} {
		fake.Override("GET "+path, func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
			serveKinshipFixture(t, "multiple", w, r)
		})
	}
	commandText(t, base, []string{"people", "kinship", "I1", "I2", "--depth", "20", "--locale", "en"},
		"I1 First ↔ I2 Second", "Closest relationship:", "first cousin", "Relationships (2)", "Common ancestors (1)", "I3 Ancestor")
}
