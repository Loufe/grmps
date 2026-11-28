package contract_test

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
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
	if version := actual.Obj("info").Str("version"); version != apiVersion {
		return fmt.Errorf("expected API %s, got %s", apiVersion, version)
	}
	for _, spec := range []resource.Object{expected, actual} {
		// Match generate-openapi.py: this enum comes from a Python set.
		op := spec.Obj("components").Obj("schemas").Obj("QueryWhereConditionArgs").Obj("properties").Obj("op")
		values, found, err := op.ArrayField("enum")
		if err != nil || !found {
			return errors.New("OpenAPI schema is missing its query operator enum")
		}
		operators := make([]string, len(values))
		for i, value := range values {
			var ok bool
			if operators[i], ok = value.(string); !ok {
				return errors.New("OpenAPI query operator enum contains a non-string")
			}
		}
		slices.Sort(operators)
		op["enum"] = resource.StringArray(operators)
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
		{"unordered query enum", func(spec resource.Object) {
			values, _, _ := spec.Obj("components").Obj("schemas").Obj("QueryWhereConditionArgs").Obj("properties").Obj("op").ArrayField("enum")
			slices.Reverse(values)
		}, true},
		{"record field", func(spec resource.Object) {
			spec.Obj("components").Obj("schemas").Obj("Person").Obj("properties")["unexpected_field"] = map[string]any{"type": "string"}
		}, false},
		{"operation", func(spec resource.Object) { delete(spec.Obj("paths").Obj("/api/people/"), "post") }, false},
		{"description", func(spec resource.Object) { spec.Obj("info")["description"] = "changed" }, false},
		{"enum member", func(spec resource.Object) {
			op := spec.Obj("components").Obj("schemas").Obj("QueryWhereConditionArgs").Obj("properties").Obj("op")
			values, _, _ := op.ArrayField("enum")
			op["enum"] = append(values, "unexpected_operator")
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			expected, actual := pinnedOpenAPISchema(t), pinnedOpenAPISchema(t)
			test.change(actual)
			if err := compareOpenAPISchema(expected, actual); (err == nil) != test.ok {
				t.Fatalf("schema drift accepted or harmless ordering rejected: %v", err)
			}
		})
	}
}
