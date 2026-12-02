package contract_test

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func TestPinnedNativeOpenAPISchemaRegeneration(t *testing.T) {
	requireContract(t)
	checkGenerated(t, "../../scripts/generate-openapi.py", "../resource/schema/openapi.json", func(embedded, generated []byte) error {
		var expected, actual resource.Object
		if err := jsoninput.Decode(embedded, &expected); err != nil {
			return err
		}
		if err := jsoninput.Decode(generated, &actual); err != nil {
			return err
		}
		return compareOpenAPISchema(expected, actual)
	})
}

func pinnedOpenAPISchema(t *testing.T) resource.Object {
	t.Helper()
	body, err := os.ReadFile("../resource/schema/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec resource.Object
	if err := jsoninput.Decode(body, &spec); err != nil {
		t.Fatal(err)
	}
	return spec
}

func compareOpenAPISchema(expected, actual resource.Object) error {
	if version := actual.Obj("info").Str("version"); !gramps.SameMinor(version, schema.OpenAPIVersion) {
		return fmt.Errorf("expected a release of API %s, got %s", schema.OpenAPIVersion, version)
	}
	if !reflect.DeepEqual(expected, actual) {
		return errors.New("native OpenAPI schema differs from internal/resource/schema/openapi.json; regenerate with make schemas")
	}
	return nil
}

func TestOpenAPISchemaComparisonDetectsSameVersionDrift(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(resource.Object)
		ok     bool
	}{
		{"unchanged", func(resource.Object) {}, true},
		{"record field", func(spec resource.Object) {
			spec.Obj("components").Obj("schemas").Obj("Person").Obj("properties")["unexpected_field"] = map[string]any{"type": "string"}
		}, false},
		{"operation", func(spec resource.Object) { delete(spec.Obj("paths").Obj("/api/people/"), "post") }, false},
		{"description", func(spec resource.Object) { spec.Obj("info")["description"] = "changed" }, false},
		{"query body field", func(spec resource.Object) {
			spec.Obj("components").Obj("schemas").Obj("QueryBodyArgs").Obj("properties")["where"] = map[string]any{"type": "array"}
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			expected, actual := pinnedOpenAPISchema(t), pinnedOpenAPISchema(t)
			test.change(actual)
			if err := compareOpenAPISchema(expected, actual); (err == nil) != test.ok {
				t.Fatalf("schema drift accepted or an unchanged schema rejected: %v", err)
			}
		})
	}
}
