package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestQueryTextPreservesUserAliases(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "synthetic-token")
	selections := []string{"gender as gender_code", "given_name as source_raw"}
	requests := 0
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		var query resource.StructuredQuery
		if jsoninput.Decode(body, &query) != nil || !slices.Equal(query.Select, selections) || r.URL.Path != "/api/people/query/" {
			t.Error("query aliases changed before reaching the API", string(body), r.URL.Path)
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"items":[{"gender_code":1,"source_raw":"Example"}],"next_after":null}`))
	}))
	defer server.Close()
	out, _, err := execute(t, "", "--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "people", "query", "--select", "gender as gender_code", "--select", "given_name as source_raw", "--count=false", "--format", "text")
	var result resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || requests != 1 {
		t.Fatal("query text failed", out, err, requests)
	}
	items := resource.List(result["items"])
	if len(items) != 1 || items[0].Str("gender_code") != "1" || items[0].Str("source_raw") != "Example" || result["complete"] != true {
		t.Fatal("query aliases or scope metadata disappeared from text", out)
	}
}

func TestSelectedRecordTextPreservesRequestedFields(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		args []string
		list bool
	}{
		{"keys", []string{"sources", "get", "S1", "--keys", "handle"}, false},
		{"native keys", []string{"sources", "get", "S1", "-q", "keys=handle"}, false},
		{"omit keys", []string{"sources", "get", "S1", "--omit-keys", "title"}, false},
		{"native skipkeys", []string{"sources", "get", "S1", "-q", "skipkeys=title"}, false},
		{"list projection", []string{"sources", "list", "--keys", "handle"}, true},
		{"stored record", []string{"sources", "show", "S1", "--result", "record"}, false},
		{"stored list", []string{"sources", "list", "--result", "record"}, true},
		{"raw API", []string{"api", "GET", "sources/s1"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register","future_code":9007199254740993,"reporef_list":[]}`)
			fake.Override("GET /api/sources/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if r.URL.Query().Get("skipkeys") == "title" {
					testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"s1","gramps_id":"S1","future_code":9007199254740993}]`))
					return
				}
				next(w, r)
			})
			args := append(slices.Clone(base), test.args...)
			out, _, err := execute(t, "", append(args, "--format", "text")...)
			var result resource.Object
			if err != nil || jsoninput.Decode([]byte(out), &result) != nil {
				t.Fatal("selected text result is not complete structured data", out, err)
			}
			if test.list {
				rows := resource.List(result["records"])
				if len(rows) != 1 || result["complete"] != true {
					t.Fatal("selected list lost its envelope", out)
				}
				result = rows[0]
			}
			if result.Str("handle") != "s1" {
				t.Fatal("explicit selection hid the requested handle", out)
			}
			if test.name == "stored record" || test.name == "stored list" || test.name == "raw API" {
				if result.Str("future_code") != "9007199254740993" {
					t.Fatal("full text result lost an unknown field or precision", out)
				}
			}
		})
	}
}

func TestProjectedTextSaveReceiptDescribesEmittedBytes(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	path := filepath.Join(t.TempDir(), "selection.txt")
	out, _, err := execute(t, "", append(base, "sources", "get", "S1", "--keys", "handle", "--format", "text", "--save", path)...)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	var selected, receipt resource.Object
	if err != nil || jsoninput.Decode(data, &selected) != nil || selected.Str("handle") != "s1" || jsoninput.Decode([]byte(out), &receipt) != nil {
		t.Fatal("selected text was not saved intact", string(data), out, err)
	}
	sum := sha256.Sum256(data)
	if receipt.Str("bytes") != fmt.Sprint(len(data)) || receipt.Str("sha256") != hex.EncodeToString(sum[:]) || receipt.Str("saved") != path {
		t.Fatal("save receipt does not describe the formatted text bytes", out)
	}
}

func TestTextJQFailureBuffersWriteOutputAndKeepsReceipt(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Original"}`)
	out, diagnostic, err := execute(t, "", append(base, "sources", "edit", "S1", "--title", "Changed", "--format", "text", "--jq", `{status_code:422}, error("stop")`, "--error-format", "json")...)
	var report resource.Object
	if err == nil || out != "" || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Str("outcome") != "updated" || report["execution_completed"] != true || report["verified"] != true {
		t.Fatal("partial jq text escaped the write buffer or lost its receipt", out, diagnostic, err)
	}
	if fake.Record(resource.Sources, "s1").Str("title") != "Changed" || len(resource.List(report["affected"])) != 1 || !strings.Contains(diagnostic, "s1") {
		t.Fatal("formatting failure hid the completed write", diagnostic)
	}
}

func TestNativeListTextPreservesRequestedProfile(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.Override("GET /api/people/{$}", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		if r.URL.Query().Get("profile") != "self" {
			t.Error("missing profile query", r.URL.Query())
		}
		w.Header().Set("X-Total-Count", "1")
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"native-person-handle","gramps_id":"I1","profile":{"name_display":"Alice Example","birth":{"date":"1889-05-02"}}}]`))
	})
	out := commandText(t, base, []string{"people", "list", "--profile", "self"}, "Records (1)", "I1", "profile:", "Alice Example", "1889-05-02")
	if strings.Contains(out, "native-person-handle") {
		t.Fatal("profile exposed a native handle", out)
	}
}
