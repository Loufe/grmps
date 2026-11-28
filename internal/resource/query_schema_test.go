package resource

import (
	"errors"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func querySchemaNames(t *testing.T, value Object, key string) []string {
	t.Helper()
	entries, found, err := value.ObjectsField(key)
	if err != nil || !found {
		t.Fatal(key, found, err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Str("name"))
	}
	return names
}

func TestNativeQuerySchemaNamespacesAndOwnership(t *testing.T) {
	for _, kind := range Types {
		value, err := querySchema(kind)
		if err != nil || value.Str("api_version") != schema.OpenAPIVersion || value.Str("query_model_version") != schema.NativeQueryModelVersion || value.Str("gramps_version") != "6.0.8" || value.Str("resource") != kind.Name {
			t.Fatal("query schema lost native pin or type", kind, value, err)
		}
		columns := querySchemaNames(t, value, "columns")
		if !slices.Contains(columns, "handle") || !slices.IsSorted(columns) || !slices.IsSorted(querySchemaNames(t, value, "collections")) || !slices.Contains(querySchemaNames(t, value, "collections"), "backlinks") {
			t.Fatal("native catalog is incomplete or unstable", value)
		}
		entries, _, _ := value.ObjectsField("columns")
		entries[0]["name"] = "corrupted-by-caller"
		value["operators"].([]any)[0] = "corrupted-by-caller"
		again, err := querySchema(kind)
		if err != nil || slices.Contains(querySchemaNames(t, again, "columns"), "corrupted-by-caller") || slices.Contains(again["operators"].([]any), any("corrupted-by-caller")) {
			t.Fatal("query discovery shared caller-owned state", again, err)
		}
	}
	person, _ := querySchema(People)
	collectionNames := querySchemaNames(t, person, "collections")
	if !slices.Contains(querySchemaNames(t, person, "columns"), "given_name") || !slices.Contains(querySchemaNames(t, person, "relationships"), "birth") || !slices.Contains(collectionNames, "events") || !slices.Contains(collectionNames, "child_refs") {
		t.Fatal("query names were inferred from writable person JSON", person)
	}
	collections, _, _ := person.ObjectsField("collections")
	for _, entry := range collections {
		if entry.Str("name") == "child_refs" && (entry.Str("condition_scope") != "reference" || !slices.Contains(entry["condition_fields"].([]any), any("frel"))) {
			t.Fatal("reciprocal ChildRef conditions mistaken for Family conditions", entry)
		}
	}
	_, err := querySchema(Type{Name: "absent", Singular: "absent"})
	var domain *fault.Error
	if !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode {
		t.Fatal("unknown native query type accepted", err)
	}
}

func querySchema(kind Type) (Object, error) { return schema.Query(kind.Kind()) }
