package resource

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestChangesPreserveObjectAndFieldPresence(t *testing.T) {
	for _, tc := range []struct{ name, before, after, want string }{
		{"add empty object", `{}`, `{"x":{}}`, `[{"field":"x","to":{}}]`},
		{"null to empty object", `{"x":null}`, `{"x":{}}`, `[{"field":"x","from":null,"to":{}}]`},
		{"scalar to empty object", `{"x":"old"}`, `{"x":{}}`, `[{"field":"x","from":"old","to":{}}]`},
		{"empty object to scalar", `{"x":{}}`, `{"x":"new"}`, `[{"field":"x","from":{},"to":"new"}]`},
		{"add populated object", `{}`, `{"x":{"leaf":"new"}}`, `[{"field":"x.leaf","to":"new"}]`},
		{"remove empty object", `{"x":{}}`, `{}`, `[{"field":"x","from":{}}]`},
		{"remove null", `{"x":null}`, `{}`, `[{"field":"x","from":null}]`},
		{"add null", `{}`, `{"x":null}`, `[{"field":"x","to":null}]`},
		{"nested null removal", `{"x":{"leaf":null}}`, `{"x":{}}`, `[{"field":"x.leaf","from":null}]`},
		{"nested empty object addition", `{"x":{}}`, `{"x":{"leaf":{}}}`, `[{"field":"x.leaf","to":{}}]`},
		{"nested update", `{"x":{"leaf":"old"}}`, `{"x":{"leaf":"new"}}`, `[{"field":"x.leaf","from":"old","to":"new"}]`},
		{"replace list", `{"x":[]}`, `{"x":[null,{}]}`, `[{"field":"x","from":[],"to":[null,{}]}]`},
		{"unchanged empty object", `{"x":{}}`, `{"x":{}}`, `[]`},
		{"unchanged null", `{"x":null}`, `{"x":null}`, `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) { assertChanges(t, tc.before, tc.after, tc.want) })
	}
}

func TestChangesIgnoreOnlyManagedFieldsAndComparedClassMarkers(t *testing.T) {
	for _, tc := range []struct{ name, before, after, want string }{
		{"managed fields", `{"handle":"old","gramps_id":"I1","change":1,"profile":{},"extended":{},"backlinks":[]}`, `{}`, `[]`},
		{"class markers", `{"_class":"Old","x":{"_class":"Old"}}`, `{"_class":"New","x":{"_class":"New"}}`, `[]`},
		{"new object with class marker", `{}`, `{"x":{"_class":"New"}}`, `[{"field":"x","to":{"_class":"New"}}]`},
		{"nested handles", `{"x":{"handle":"old"}}`, `{"x":{"handle":"new"}}`, `[{"field":"x.handle","from":"old","to":"new"}]`},
		{"whole date", `{"date":{"_class":"Date","dateval":[0,0,1880,false],"year":1880},"x":{"date":{"dateval":[0,0,1,false]}}}`, `{"date":{"_class":"Date","dateval":[0,0,1881,false],"year":1881},"x":{"date":{"dateval":[0,0,1,false]}}}`, `[{"field":"date","from":{"_class":"Date","dateval":[0,0,1880,false],"year":1880},"to":{"_class":"Date","dateval":[0,0,1881,false],"year":1881}}]`},
		{"added date", `{}`, `{"date":{"dateval":[0,0,1880,false]}}`, `[{"field":"date","to":{"dateval":[0,0,1880,false]}}]`},
		{"date class marker", `{"date":{"_class":"Date","dateval":[]}}`, `{"date":{"dateval":[]}}`, `[]`},
		{"stable field order", `{"z":null,"a":1}`, `{"a":2}`, `[{"field":"a","from":1,"to":2},{"field":"z","from":null}]`},
	} {
		t.Run(tc.name, func(t *testing.T) { assertChanges(t, tc.before, tc.after, tc.want) })
	}
}

func TestComponentChangesKeepDateParts(t *testing.T) {
	before := Object{"date": map[string]any{"dateval": []any{0, 0, 1880, false}, "year": 1880, "text": ""}}
	after := Object{"date": map[string]any{"dateval": []any{0, 0, 1880, false}, "year": 1880, "text": "about"}}
	if got := ComponentChanges(before, after); len(got) != 1 || got[0].Str("field") != "date.text" {
		t.Fatal(got)
	}
}

func assertChanges(t *testing.T, beforeJSON, afterJSON, wantJSON string) {
	t.Helper()
	var before, after Object
	var want []Object
	for _, input := range []struct {
		text   string
		target any
	}{{beforeJSON, &before}, {afterJSON, &after}, {wantJSON, &want}} {
		if err := jsoninput.Decode([]byte(input.text), input.target); err != nil {
			t.Fatal(err)
		}
	}
	if got := Changes(before, after); !reflect.DeepEqual(got, want) {
		t.Fatalf("Changes(%s, %s) = %#v, want %#v", beforeJSON, afterJSON, got, want)
	}
}

func FuzzChangesDetectStructuralDifferences(f *testing.F) {
	for _, pair := range [][2]string{
		{`{}`, `{"x":{}}`}, {`{"x":null}`, `{}`}, {`{"x":null}`, `{"x":{}}`},
		{`{"x":1}`, `{"x":{}}`}, {`{"x":{}}`, `{"x":{"leaf":null}}`},
		{`{"x":{"_class":"Old"}}`, `{"x":{"_class":"New"}}`},
		{`{"x":[]}`, `{"x":[null,{}]}`},
		{`{"d":{"_class":"Date","dateval":[]}}`, `{"d":{"dateval":[]}}`},
		{`{"d":{"dateval":[1]}}`, `{"d":{"dateval":[2]}}`},
	} {
		f.Add(pair[0], pair[1])
	}
	f.Fuzz(func(t *testing.T, beforeJSON, afterJSON string) {
		if len(beforeJSON)+len(afterJSON) > 64<<10 {
			t.Skip()
		}
		var before, after Object
		if jsoninput.Decode([]byte(beforeJSON), &before) != nil || jsoninput.Decode([]byte(afterJSON), &after) != nil {
			t.Skip()
		}
		equal := reflect.DeepEqual(comparableChangeFields(before, true), comparableChangeFields(after, true))
		if unchanged := len(Changes(before, after)) == 0; unchanged != equal {
			t.Fatalf("diff equality disagrees with stored field equality: before=%s after=%s", beforeJSON, afterJSON)
		}
	})
}

// Compare stored fields independently of diff paths and presentation. Lists
// remain complete values, matching the atomic list replacements in a diff.
func comparableChangeFields(record Object, root bool) Object {
	out := Object{}
	for key, value := range record {
		if key == "_class" || root && (key == "handle" || key == "gramps_id" || key == "change" || key == "profile" || key == "extended" || key == "backlinks") {
			continue
		}
		if object, ok := value.(map[string]any); ok {
			value = comparableChangeFields(object, false)
		}
		out[key] = value
	}
	return out
}
