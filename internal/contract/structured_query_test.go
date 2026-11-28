package contract_test

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestStructuredQueryContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Ada", "--surname", "Smith")
	s.command(t, "", "people", "create", "--given", "Anne", "--surname", "Smith")
	s.command(t, "", "people", "create", "--given", "Beatrice", "--surname", "Jones")
	place := s.written(t, "", "places", "create", "--input", `{"name":{"value":"London"},"title":"London"}`)
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1815", "--place", place.Str("handle"), "--to", "person:"+person.Str("handle"), "--primary", "birth")
	s.command(t, "", "events", "create", "--type", "Residence", "--date", "1840", "--to", "person:"+person.Str("handle"))
	release, err := lock.Write(t.Context(), s.sharedWriteLockPath(), lock.Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, kind := range resource.Types {
		result := s.command(t, "", "--lock-timeout", "0", kind.Name, "query", "--select", "handle", "--page-size", "1", "--all")
		if result["complete"] != true || result["outcome"] != nil || result.Str("total") != result.Str("count") {
			t.Fatal("typed query did not exhaust native collection without write lock", kind.Name, result)
		}
	}
	query := s.command(t, "", "people", "query", "--select", "handle", "--select", "birth.place.title as birthplace", "--select", "count(events) as events", "--where-expr", "surname == 'Smith'", "--order-by", "given_name", "--page-size", "1", "--all")
	items := resource.List(query["items"])
	if query.Str("total") != "2" || query.Str("pages") != "2" || len(items) != 2 || items[0].Str("birthplace") != "London" || items[0].Str("events") != "2" {
		t.Fatal("native joins, aggregate or pagination changed", query)
	}
	filtered := s.command(t, "", "people", "query", "--input", `{"select":["handle",{"count_of":{"relationship":"events"},"as":"events"}],"where":[{"or":[{"column":{"count_of":{"relationship":"events"}},"op":"gte","value":2},{"exists":{"relationship":"notes"}}]}]}`)
	if filtered.Str("total") != "1" || resource.List(filtered["items"])[0].Str("handle") != person.Str("handle") {
		t.Fatal("native structured conditions changed", filtered)
	}
	for _, test := range []struct {
		name, input, total string
		flags              []string
	}{
		{"array replaces expression", `{"where_expr":"surname == 'Jones'"}`, "2", []string{"--where", `[{"column":"surname","op":"eq","value":"Smith"}]`}},
		{"expression replaces array", `{"where":[{"column":"surname","op":"eq","value":"Jones"}]}`, "2", []string{"--where-expr", "surname == 'Smith'"}},
		{"empty array clears expression", `{"where_expr":"surname == 'Jones'"}`, "3", []string{"--where", `[]`}},
		{"empty array clears array", `{"where":[{"column":"surname","op":"eq","value":"Jones"}]}`, "3", []string{"--where", `[]`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := []string{"people", "query", "--select", "handle", "--input", test.input}
			result := s.command(t, "", append(args, test.flags...)...)
			if result.Str("total") != test.total || result.Str("count") != test.total || result["complete"] != true {
				t.Fatal("native query condition override changed results", result)
			}
		})
	}
}
