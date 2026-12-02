package resource

import (
	"encoding/json"
	"strings"
	"testing"
)

type typeHolder struct {
	Type Type `json:"Type"`
}

func TestTypesSaveTheirAPINameAndRefuseOtherNames(t *testing.T) {
	for _, kind := range Types {
		data, err := json.Marshal(typeHolder{kind})
		if err != nil || string(data) != `{"Type":"`+kind.Name+`"}` {
			t.Fatalf("%s saved as %s %v", kind, data, err)
		}
		var saved typeHolder
		if err := json.Unmarshal(data, &saved); err != nil || saved.Type != kind {
			t.Fatalf("%s read back as %v %v", kind, saved.Type, err)
		}
	}
	for _, name := range []string{"person", "note", "Person", "", "unknown"} {
		var saved typeHolder
		if err := json.Unmarshal([]byte(`{"Type":"`+name+`"}`), &saved); err == nil {
			t.Fatalf("saved type %q accepted as %v", name, saved.Type)
		}
	}
}

func TestTitleNamesEveryRecordType(t *testing.T) {
	note := "Line one\nline two " + strings.Repeat("x", 200)
	for _, tc := range []struct {
		kind   Type
		record Object
		title  string
	}{
		{People, Object{"primary_name": map[string]any{"first_name": "Ada", "surname_list": []any{map[string]any{"prefix": "van", "surname": "Example"}}}}, "Ada van Example"},
		{People, Object{"profile": map[string]any{"name_display": "Example, Ada"}}, "Example, Ada"},
		{Families, Object{"type": "Married", "profile": map[string]any{"marriage": map[string]any{"date": "1880", "place_name": "Town"}}}, "Married 1880, Town"},
		{Families, Object{"type": "Unknown"}, "Unknown"},
		{Events, Object{"type": "Birth", "profile": map[string]any{"date": "1880"}, "description": "Birth of Ada"}, "Birth 1880 Birth of Ada"},
		{Events, Object{"type": "Census", "description": "Census"}, "Census"},
		{Places, Object{"title": "Town, County", "name": map[string]any{"value": "Town"}}, "Town, County"},
		{Places, Object{"name": map[string]any{"value": "Town"}}, "Town"},
		{Places, Object{"profile": map[string]any{"name": "Town, County"}}, "Town, County"},
		{Sources, Object{"title": "Register", "author": "Clerk"}, "Register"},
		{Citations, Object{"page": "p. 12"}, "p. 12"},
		{Repositories, Object{"name": "Archive"}, "Archive"},
		{Media, Object{"desc": "Register scan", "path": "scan.jpg"}, "Register scan"},
		{Notes, Object{"text": map[string]any{"string": note}}, Shorten(note, 160)},
		{Tags, Object{"name": "Research"}, "Research"},
	} {
		if got := tc.kind.Title(tc.record); got != tc.title {
			t.Errorf("%s title %q, want %q", tc.kind.Singular, got, tc.title)
		}
	}
}
