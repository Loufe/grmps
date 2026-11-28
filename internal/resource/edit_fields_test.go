package resource

import (
	"reflect"
	"testing"
)

func TestEditableFieldsFollowEachTypesSchema(t *testing.T) {
	for kind, want := range map[Type]EditFields{
		People:       {HandleLists: []string{"citation_list", "note_list", "tag_list"}, LinkLists: []string{"event_ref_list", "media_list", "person_ref_list"}, Attributes: true, Dates: true},
		Families:     {HandleLists: []string{"citation_list", "note_list", "tag_list"}, LinkLists: []string{"event_ref_list", "media_list"}, Attributes: true},
		Repositories: {HandleLists: []string{"note_list", "tag_list"}},
		Notes:        {HandleLists: []string{"tag_list"}},
		Tags:         {},
	} {
		if got := EditableFields(kind); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want %+v", kind, got, want)
		}
	}
	for _, kind := range Types {
		EditableFields(kind)
	}
}
