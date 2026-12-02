package resource

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func testFilterCatalog(t *testing.T) Object {
	t.Helper()
	var catalog Object
	if err := jsoninput.Decode([]byte(`{"people":{"filters":[{"name":"Existing","comment":"","function":"and","invert":false,"rules":[{"name":"Text","values":["value"],"regex":false}]}],"rules":[{"rule":"Text","labels":["Text"],"types":[{"type":"text"}]},{"rule":"Number","labels":["Count"],"types":[{"type":"integer","min":0,"max":32}]},{"rule":"Boolean","labels":["Flag"],"types":[{"type":"boolean"}]},{"rule":"Choice","labels":["Choice"],"types":[{"type":"select","options":[{"value":"A","label":"A"}]}]},{"rule":"Filter","labels":["Filter name"],"types":[{"type":"filter","namespace":"Person"}]}]}}`), &catalog); err != nil {
		t.Fatal(err)
	}
	return catalog
}

func TestSavedFilterValidationRetainsExactNumbersAndRejectsInvalidRules(t *testing.T) {
	catalog := testFilterCatalog(t)
	for _, test := range []struct {
		input, want string
	}{
		{`{"rules":[{"name":"Text","values":[9007199254740993]}]}`, "9007199254740993"},
		{`{"rules":[{"name":"Boolean","values":[true]}]}`, "1"},
		{`{"rules":[{"name":"Boolean","values":["false"]}]}`, "0"},
		{`{"rules":[{"name":"Number","values":[32]}]}`, "32"},
		{`{"rules":[{"name":"Choice","values":["A"]}]}`, "A"},
	} {
		patch, err := FilterInput([]byte(test.input))
		if err != nil {
			t.Fatal(err)
		}
		patch["name"] = "New"
		filter, err := NormalizeSavedFilter(catalog, "people", patch)
		if err != nil {
			t.Fatal(test.input, err)
		}
		values, _, _ := List(filter["rules"])[0].ArrayField("values")
		if len(values) != 1 || values[0] != test.want {
			t.Fatal("value changed", test.input, filter)
		}
	}
	invalidInput := func(input string) error {
		t.Helper()
		patch, err := FilterInput([]byte(input))
		if err != nil {
			t.Fatal("expected JSON object to parse", input, err)
		}
		patch["name"] = "New"
		_, err = NormalizeSavedFilter(catalog, "people", patch)
		var domain *fault.Error
		if err != nil && (!errors.As(err, &domain) || domain.Code != fault.InvalidInputCode) {
			t.Fatal("saved-filter input error is not invalid input", input, err)
		}
		return err
	}
	for _, input := range []string{
		`{"rules":[{"name":"Absent","values":[]}]}`,
		`{"rules":[{"name":"Text","values":[]}]}`,
		`{"rules":[{"name":"Text"}]}`,
		`{"rules":[{"name":"Number","values":[-1]}]}`,
		`{"rules":[{"name":"Number","values":[33]}]}`, `{"rules":[{"name":"Number","values":[1.5]}]}`,
		`{"rules":[{"name":"Boolean","values":["yes"]}]}`, `{"rules":[{"name":"Choice","values":["B"]}]}`,
		`{"rules":[{"name":"Filter","values":["Absent"]}]}`,
		// The server would store these changed: coerced or discarded.
		`{"invert":"yes","rules":[{"name":"Text","values":["a"]}]}`, `{"invert":1,"rules":[{"name":"Text","values":["a"]}]}`,
		`{"rules":[{"name":"Text","values":["a"],"regex":"yes"}]}`,
		`{"namespace":"Person","rules":[{"name":"Text","values":["a"]}]}`,
	} {
		if invalidInput(input) == nil {
			t.Fatal("invalid rule accepted", input)
		}
	}
	// The server's schema rejects these before saving: function, nonempty
	// rules, comment and unknown fields, and in filters.py RuleSchema a required
	// name and Boolean regex without null, and scalar values (:347-355).
	for _, input := range []string{
		`{"rules":[]}`, `{"function":"xor","rules":[{"name":"Text","values":["a"]}]}`,
		`{"comment":null,"rules":[{"name":"Text","values":["a"]}]}`, `{"invertr":true,"rules":[{"name":"Text","values":["a"]}]}`,
		`{"rules":[{"name":"Text","values":["a"],"namespace":"Person"}]}`, `{"invert":null,"rules":[{"name":"Text","values":["a"]}]}`,
		`{"rules":[{"name":"Text","values":[null]}]}`, `{"rules":[{"name":"Text","values":[{}]}]}`,
		`{"rules":[{"values":[]}]}`, `{"rules":[{"rules":[{"name":"Text","values":["a"]}]}]}`,
		`{"rules":[{"name":"Text","values":["a"],"regex":null}]}`, `{"rules":"Text"}`,
	} {
		if err := invalidInput(input); err != nil {
			t.Fatal("server schema check duplicated", input, err)
		}
	}
	// A malformed catalog is the server's fault, not the input's.
	broken := testFilterCatalog(t)
	List(broken.Obj("people")["rules"])[0]["types"] = []any{map[string]any{"type": "text"}, map[string]any{"type": "text"}}
	var domain *fault.Error
	if _, err := NormalizeSavedFilter(broken, "people", Object{"name": "New", "rules": []any{map[string]any{"name": "Text", "values": []any{"a"}}}}); err == nil || errors.As(err, &domain) {
		t.Fatal("malformed native catalog was reported as invalid input", err)
	}
	for _, input := range []string{`null`, `[]`, `{`} {
		if _, err := FilterInput([]byte(input)); err == nil {
			t.Fatal("non-object filter accepted", input)
		}
	}
}

func TestSavedFilterCycleValidation(t *testing.T) {
	catalog := testFilterCatalog(t)
	filter := FindSavedFilter(catalog, "people", "Existing")
	filter["rules"] = []any{map[string]any{"name": "Filter", "values": []any{"Existing"}}}
	if err := ValidateSavedFilterCycles(catalog, "people", filter); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatal("self-referencing filter accepted", err)
	}
}

func TestNamedFilterReadRetainsSelectionAndRejectsDefinitionChange(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			catalog := testFilterCatalog(t)
			read := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/filters/" {
					if read && changed {
						FindSavedFilter(catalog, "people", "Existing")["comment"] = "changed during pagination"
					}
					body, _ := Encode(catalog)
					testcheck.Check(t).Result(w.Write(body))
					return
				}
				if r.URL.Path != "/api/people/" || r.URL.Query().Get("filter") != "Existing" {
					t.Error("native named selection changed", r.URL)
				}
				filter, err := FilterInput([]byte(r.URL.Query().Get("rules")))
				if rules := List(filter["rules"]); err != nil || len(rules) != 1 || rules[0].Str("name") != "MatchesQuery" {
					t.Error("missing native cache revision", filter, err)
				}
				read = true
				w.Header().Set("X-Total-Count", "1")
				testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"selected","unknown":9007199254740993}]`))
			}))
			defer server.Close()
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "fake"}}})
			query := url.Values{"filter": {"Existing"}}
			result, err := ReadCollection(t.Context(), client, "people/", query, 1)
			if changed {
				if err == nil || len(result.Records) != 0 || !strings.Contains(err.Error(), "changed") {
					t.Fatal("changed definitions returned a partial read", result, err)
				}
			} else if err != nil || !result.Complete || result.Records[0].Str("unknown") != "9007199254740993" {
				t.Fatal("named read changed native records", result, err)
			}
			if query.Get("rules") != "" {
				t.Fatal("cache revision modified caller-owned query")
			}
		})
	}
}
