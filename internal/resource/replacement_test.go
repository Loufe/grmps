package resource

import (
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestReplacementRequiresEveryExistingField(t *testing.T) {
	const original = `{"handle":"p1","note_list":[],"primary_name":{"first_name":"Ada","surname_list":[{"surname":"Smith","prefix":"de","primary":true}]},"event_ref_list":[{"ref":"e1","role":"Primary","citation_list":[],"future":"keep"},{"ref":"e2","role":"Witness","citation_list":[]}],"change":1,"profile":{},"extended":{},"backlinks":{}}`
	cases := []struct{ name, replacement, missing string }{
		{"unchanged", original, ""},
		{"missing list", `{"handle":"p1"}`, "event_ref_list"},
		{"explicit clear", `{"handle":"p1","note_list":[],"primary_name":{"first_name":"Ada","surname_list":[]},"event_ref_list":[]}`, ""},
		{"partial surname", `{"handle":"p1","note_list":[],"primary_name":{"first_name":"Ada","surname_list":[{"surname":"Jones","primary":true}]},"event_ref_list":[]}`, "primary_name.surname_list[0].prefix"},
		{"reordered links", `{"handle":"p1","note_list":[],"primary_name":{"first_name":"Ada","surname_list":[]},"event_ref_list":[{"ref":"e2","role":"Witness","citation_list":[]},{"ref":"e1","role":"Primary","citation_list":[],"future":"keep"}]}`, ""},
		{"unknown link field omitted", `{"handle":"p1","note_list":[],"primary_name":{"first_name":"Ada","surname_list":[]},"event_ref_list":[{"ref":"e1","role":"Primary","citation_list":[]}]}`, "event_ref_list[0].future"},
		{"new link", `{"handle":"p1","note_list":[],"primary_name":{"first_name":"Ada","surname_list":[]},"event_ref_list":[{"ref":"e3","role":"Witness"}]}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var before, after Object
			if err := jsoninput.Decode([]byte(original), &before); err != nil {
				t.Fatal(err)
			}
			if err := jsoninput.Decode([]byte(tc.replacement), &after); err != nil {
				t.Fatal(err)
			}
			if missing, err := MissingField(People, before, after); err != nil || missing != tc.missing {
				t.Fatalf("missing=%q, want %q, err=%v", missing, tc.missing, err)
			}
		})
	}
}

func TestReplacementExemptsOnlySchemaOwnedDateResponseFields(t *testing.T) {
	var before Object
	if err := jsoninput.Decode([]byte(`{"alternate_names":[{"first_name":"Alternate","date":{"calendar":0,"dateval":[0,0,0,false],"format":null,"modifier":0,"newyear":0,"quality":0,"sortval":0,"text":"","year":0,"future":9007199254740993}}],"extension":{"date":{"_class":"Date","format":null,"year":1900}},"format":1,"year":1900}`), &before); err != nil {
		t.Fatal(err)
	}
	after, _ := Clone(before)
	date := List(after["alternate_names"])[0].Obj("date")
	delete(date, "format")
	delete(date, "year")
	if missing, err := MissingField(People, before, after); err != nil || missing != "" {
		t.Fatal("native date response fields remain mandatory", missing, err)
	}
	for _, tc := range []struct {
		object Object
		key    string
		want   string
	}{
		{date, "future", "alternate_names[0].date.future"},
		{date, "calendar", "alternate_names[0].date.calendar"},
		{date, "dateval", "alternate_names[0].date.dateval"},
		{after.Obj("extension").Obj("date"), "format", "extension.date.format"},
		{after.Obj("extension").Obj("date"), "year", "extension.date.year"},
		{after, "format", "format"},
		{after, "year", "year"},
	} {
		value := tc.object[tc.key]
		delete(tc.object, tc.key)
		missing, err := MissingField(People, before, after)
		tc.object[tc.key] = value
		if err != nil || missing != tc.want {
			t.Fatalf("stored metadata was exempted: got %q, %v; want %q", missing, err, tc.want)
		}
	}
}
