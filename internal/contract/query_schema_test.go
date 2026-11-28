package contract_test

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func TestPinnedNativeQueryModelRegeneration(t *testing.T) {
	requireContract(t)
	checkGenerated(t, "../../scripts/generate-query-model.py", "../resource/schema/query_model.json", func(embedded, generated []byte) error {
		if !bytes.Equal(embedded, generated) {
			return errors.New("native query catalog differs from internal/resource/schema/query_model.json; regenerate with make schemas")
		}
		return nil
	})
}

func TestNativeQueryDiscoveryContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Ada", "--surname", "Smith")
	child := s.written(t, "", "people", "create", "--given", "Anne", "--surname", "Smith")
	place := s.written(t, "", "places", "create", "--input", `{"name":{"value":"London"},"title":"London"}`)
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1815", "--place", place.Str("handle"), "--to", "person:"+person.Str("handle"), "--primary", "birth")
	s.command(t, "", "events", "create", "--type", "Residence", "--date", "1840", "--to", "person:"+person.Str("handle"))
	s.command(t, "", "families", "create", "--father", person.Str("handle"), "--child", child.Str("handle"))
	for _, kind := range resource.Types {
		t.Run(kind.Name, func(t *testing.T) {
			catalog := s.command(t, "", "query-schema", kind.Name)
			args := []string{kind.Name, "query", "--all"}
			for _, section := range []string{"columns", "relationships", "collections"} {
				entries, _, err := catalog.ObjectsField(section)
				if err != nil {
					t.Fatal(err)
				}
				for i, entry := range entries {
					selection := entry.Str("name")
					switch section {
					case "relationships":
						selection += ".handle"
					case "collections":
						selection = entry.Str("select")
					}
					args = append(args, "--select", fmt.Sprintf("%s as %s_%d", selection, section, i))
				}
			}
			result := s.command(t, "", args...)
			if result["complete"] != true || result.Str("total") != result.Str("count") {
				t.Fatal("advertised native namespaces did not execute exhaustively", result)
			}
		})
	}
	joined := s.command(t, "", "people", "query", "--select", "given_name", "--select", "birth.place.title as birthplace", "--select", "count(events) as events", "--where-expr", "given_name == 'Ada'")
	rows := resource.List(joined["items"])
	if len(rows) != 1 || rows[0].Str("birthplace") != "London" || rows[0].Str("events") != "2" || rows[0].Str("given_name") != "Ada" {
		t.Fatal("registered columns, multiple hops and counts disagreed with native data", joined)
	}
	family := s.command(t, "", "families", "query", "--select", "father.given_name as father", "--select", "count(children) as children")
	rows = resource.List(family["items"])
	if len(rows) != 1 || rows[0].Str("father") != "Ada" || rows[0].Str("children") != "1" {
		t.Fatal("family relationship/count namespaces disagreed with native data", family)
	}
	childRefs := s.command(t, "", "people", "query", "--select", "count(child_refs) as child_refs", "--where-expr", "given_name == 'Anne'")
	rows = resource.List(childRefs["items"])
	if len(rows) != 1 || rows[0].Str("child_refs") != "1" {
		t.Fatal("reciprocal-reference collection disagreed with native data", childRefs)
	}
	model, err := schema.Query(resource.People.Kind())
	if err != nil {
		t.Fatal(err)
	}
	operators, _ := model["operators"].([]any)
	if len(operators) == 0 {
		t.Fatal("query model advertises no operators", model)
	}
	values := map[string]any{"eq": "Smith", "ne": "other", "lt": "Z", "lte": "Smith", "gt": "A", "gte": "Smith", "like": "Sm%", "regex": "^Smith$", "contains": "mit", "in": []string{"Smith"}}
	for _, op := range operators {
		input, err := resource.Encode(resource.Object{"select": []string{"handle"}, "where": []resource.Object{{"column": "surname", "op": op, "value": values[op.(string)]}}})
		if err != nil {
			t.Fatal(err)
		}
		result := s.command(t, "", "people", "query", "--input", string(input))
		if result.Str("total") != "2" || result.Str("count") != "2" || result["complete"] != true {
			t.Fatal("advertised operator disagreed with native filtering", op, result)
		}
	}
}
