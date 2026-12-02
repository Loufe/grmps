package schema_test

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource/schema"
)

func TestFieldLabel(t *testing.T) {
	t.Parallel()
	person, unknown := schema.Kind{Name: "people", Singular: "person"}, schema.Kind{Singular: "name_group"}
	for _, test := range []struct {
		kind       schema.Kind
		path, want string
	}{
		{person, "attribute_list", "Attributes"},
		{person, "primary_name.first_name", "Name › Given name"},
		{person, "event_ref_list[2].citation_list[0]", "Event references 3 › Citations 1"},
		{person, "event_ref_list[0].ref", "Event references 1"},
		{person, "invented_field.citation_list", "invented field › citation list"},
		{unknown, "group", "group"},
		{schema.Kind{}, "full_name", "full name"},
	} {
		if got := test.kind.FieldLabel(test.path); got != test.want {
			t.Errorf("%s %s: got %q, want %q", test.kind.Singular, test.path, got, test.want)
		}
	}
}
