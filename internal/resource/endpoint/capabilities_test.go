package endpoint

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestCapabilitiesReportLiveVersionAndSchemaDifferences(t *testing.T) {
	document, err := os.ReadFile("../schema/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec map[string]any
	if err := json.Unmarshal(document, &spec); err != nil {
		t.Fatal(err)
	}
	paths := spec["paths"].(map[string]any)
	delete(paths, "/api/chat/")
	paths["/api/future/"] = map[string]any{"get": map[string]any{}}
	person := spec["components"].(map[string]any)["schemas"].(map[string]any)["Person"].(map[string]any)["properties"].(map[string]any)
	person["sex"] = person["gender"]
	delete(person, "gender")
	for _, tc := range []struct {
		name, api, advertisedAPI, gramps string
		tested                           bool
	}{
		{"matching minors", schema.OpenAPIVersion + ".1", schema.OpenAPIVersion + ".1", schema.GrampsVersion + ".9", true},
		{"metadata API mismatch", "9.0.0", schema.OpenAPIVersion + ".0", schema.GrampsVersion + ".0", false},
		{"advertised API mismatch", schema.OpenAPIVersion + ".0", "9.0.0", schema.GrampsVersion + ".0", false},
		{"Gramps mismatch", schema.OpenAPIVersion + ".0", schema.OpenAPIVersion + ".0", "99.0.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec["info"].(map[string]any)["version"] = tc.advertisedAPI
			live, err := json.Marshal(spec)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/openapi.json":
					testcheck.Check(t).Result(w.Write(live))
				case "/api/metadata/":
					testcheck.Check(t).Result(fmt.Fprintf(w, `{"gramps":{"version":%q},"gramps_webapi":{"version":%q},"server":{"ocr":true}}`, tc.gramps, tc.api))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := Capabilities(t.Context(), client)
			if err != nil {
				t.Fatal(err)
			}
			operations, schemas := result.Operations, result.Schemas
			if result.TestedVersions != tc.tested || result.Live.APIVersion != tc.api || result.Live.AdvertisedAPIVersion != tc.advertisedAPI || result.Live.GrampsVersion != tc.gramps || result.Pinned.APIVersion != schema.OpenAPIVersion {
				t.Fatal("version agreement not reported", result)
			}
			if !reflect.DeepEqual(operations.Missing, []APIOperation{{"POST", "/api/chat/", CoverageRaw, "AI chat assistant"}}) || !reflect.DeepEqual(operations.Added, []string{"GET /api/future/"}) {
				t.Fatal("operation differences", operations)
			}
			if !reflect.DeepEqual(schemas.Changed, []schema.SchemaChange{{Schema: "Person", MissingFields: []string{"gender"}, AddedFields: []string{"sex"}}}) || len(schemas.Missing)+len(schemas.Added) != 0 {
				t.Fatal("schema differences", schemas)
			}
		})
	}
}
