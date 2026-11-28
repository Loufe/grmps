package resource

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestCheckedRecordFieldsDistinguishMissingNullAndWrongShapes(t *testing.T) {
	record := Object{"null": nil, "object": map[string]any{}, "array": []any{}, "bad": "text", "mixed": []any{map[string]any{}, false}}
	for _, key := range []string{"null", "bad", "array"} {
		if _, found, err := record.ObjectField(key); !found || err == nil {
			t.Fatalf("ObjectField(%s) accepted a present non-object", key)
		}
	}
	for _, key := range []string{"null", "bad", "object"} {
		if _, found, err := record.ArrayField(key); !found || err == nil {
			t.Fatalf("ArrayField(%s) accepted a present non-array", key)
		}
	}
	if _, found, err := record.ObjectField("missing"); found || err != nil {
		t.Fatal(found, err)
	}
	if _, found, err := record.ObjectsField("missing"); found || err != nil {
		t.Fatal(found, err)
	}
	if _, found, err := record.ObjectsField("mixed"); !found || err == nil {
		t.Fatal("mixed entries were silently dropped")
	}
	if objects, found, err := record.ObjectsField("array"); !found || err != nil || objects == nil {
		t.Fatal(objects, found, err)
	}
}

func TestHandlesFieldRejectsMalformedEntries(t *testing.T) {
	record := Object{"null": nil, "bad": "text", "array": []any{}, "handles": []any{"h1", "h2"}, "empty": []any{"h1", ""}, "number": []any{json.Number("1")}}
	for _, key := range []string{"null", "bad", "empty", "number"} {
		if _, found, err := record.HandlesField(key); !found || err == nil {
			t.Fatalf("HandlesField(%s) accepted a malformed handle list", key)
		}
	}
	if handles, found, err := record.HandlesField("missing"); found || err != nil || handles != nil {
		t.Fatal(handles, found, err)
	}
	if handles, found, err := record.HandlesField("array"); !found || err != nil || handles == nil || len(handles) != 0 {
		t.Fatal(handles, found, err)
	}
	handles, found, err := record.HandlesField("handles")
	if !found || err != nil || !reflect.DeepEqual(handles, []string{"h1", "h2"}) {
		t.Fatal(handles, found, err)
	}
	handles[0] = "changed"
	if record["handles"].([]any)[0] != "h1" {
		t.Fatal("HandlesField returned a borrowed list")
	}
}

func TestDisplayAccessorsReadStoredObjects(t *testing.T) {
	value := Object{"decoded": map[string]any{"id": "a"}, "stored": Object{"id": "b"}, "list": []any{map[string]any{"id": "c"}, Object{"id": "d"}, "skip"}, "objects": []Object{{"id": "e"}}}
	if value.Obj("decoded").Str("id") != "a" || value.Obj("stored").Str("id") != "b" || value.Obj("list") != nil {
		t.Fatal("Obj missed an object or accepted a list", value)
	}
	if list := List(value["list"]); len(list) != 2 || list[1].Str("id") != "d" {
		t.Fatal("List missed a stored object", list)
	}
	if list := List(value["objects"]); len(list) != 1 || list[0].Str("id") != "e" {
		t.Fatal("List missed a stored object list", list)
	}
}

func TestRecordJSONPreservesUnknownNumbersAndNulls(t *testing.T) {
	var record Object
	if err := jsoninput.Decode([]byte(`{"future":{"large":9007199254740993,"null":null,"empty":[],"objects":[{"x":1}]}}`), &record); err != nil {
		t.Fatal(err)
	}
	future, _, err := record.ObjectField("future")
	if err != nil || future["large"] != json.Number("9007199254740993") {
		t.Fatal(future, err)
	}
	if _, present := future["null"]; !present {
		t.Fatal("null was lost")
	}
	if _, present := future["missing"]; present {
		t.Fatal("missing field was added")
	}
	copy, err := Clone(record)
	if err != nil || !reflect.DeepEqual(record, copy) {
		t.Fatal("JSON representation changed", copy, err)
	}
}

func TestRecordBuildersProduceCanonicalJSON(t *testing.T) {
	family, err := NewFamilyMembers("father", "", []string{"child"}, "Birth", "Birth", []string{"citation"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	style, err := ParseTextStyle("name", "bold=0:4")
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []Object{family, style} {
		canonical, err := Clone(record)
		if err != nil || !reflect.DeepEqual(record, canonical) {
			t.Fatal("builder needs JSON normalization", record, canonical, err)
		}
	}
	children, _, err := family.ObjectsField("child_ref_list")
	if err != nil || len(children) != 1 || children[0].Str("ref") != "child" {
		t.Fatal(children, err)
	}
	family["father_handle"] = "child"
	if err := ValidateFamilyParents(family); err == nil {
		t.Fatal("builder's child list escaped validation")
	}
}

func TestMutationsRejectMalformedStoredContainers(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		edit        func(Object) error
	}{
		{"nested handles", `{"primary_name":null}`, func(o Object) error { return EditHandleList(o, "primary_name.citation_list", []string{"c"}, nil) }},
		{"link list", `{"event_ref_list":{}}`, func(o Object) error {
			return EditLink(o, LinkOperation{Path: "event_ref_list", Action: "add", Match: Object{"ref": "e"}, Value: Object{"ref": "e", "role": "Primary"}})
		}},
		{"URL entries", `{"urls":[{"path":"old"},false]}`, func(o Object) error { return AppendURL(o, Object{"path": "new"}) }},
		{"alternate names", `{"primary_name":{"first_name":"Old","surname_list":[]},"alternate_names":[false]}`, func(o Object) error {
			_, err := AppendName(o, Object{"first_name": "New", "surname_list": []any{}})
			return err
		}},
		{"primary events", `{"event_ref_list":"broken","birth_ref_index":0}`, func(o Object) error { return ClearPrimaryEvent(o, "birth", nil) }},
		{"detached events", `{"event_ref_list":null}`, func(o Object) error { return DetachEvent(o, "e", "Primary", false, false) }},
		{"family children", `{"child_ref_list":[false]}`, ValidateFamilyParents},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var record Object
			if err := jsoninput.Decode([]byte(tc.input), &record); err != nil {
				t.Fatal(err)
			}
			before, err := Clone(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.edit(record); err == nil {
				t.Fatal("malformed stored data was accepted")
			}
			if !reflect.DeepEqual(before, record) {
				t.Fatal("rejected mutation changed the record", record)
			}
		})
	}
}

func TestNameIdentityIgnoresUnicodeFormAndCase(t *testing.T) {
	name := func(given, surname string) Object {
		return Object{"first_name": given, "surname_list": []any{map[string]any{"surname": surname}}}
	}
	for _, tc := range []struct {
		a, b  Object
		equal bool
	}{
		{name("José", "García"), name("Jose\u0301", "Garci\u0301a"), true},
		{name("JOSÉ", "GARCÍA"), name("josé", "garcía"), true},
		{name("Jürgen", "STRASSE"), name("jürgen", "Straße"), true},
		{name(" Ada  Maria ", "Byron"), name("Ada Maria", "Byron"), true},
		{name("José", "García"), name("Jose", "Garcia"), false},
		{name("Ada", "Byron"), name("Ada", "Byrne"), false},
	} {
		if NameIdentityEqual(tc.a, tc.b) != tc.equal || NameIdentityEqual(tc.b, tc.a) != tc.equal {
			t.Errorf("%v / %v: want equal=%v", tc.a, tc.b, tc.equal)
		}
	}
	person := Object{"primary_name": map[string]any(name("Ada", "Byron")), "alternate_names": []any{map[string]any(name("José", "García"))}}
	path, err := AppendName(person, name("JOSE\u0301", "GARCI\u0301A"))
	if err != nil || path != "alternate_names.0" || len(List(person["alternate_names"])) != 1 {
		t.Fatal("decomposed or differently cased name added a duplicate alternate", path, person, err)
	}
	if List(person["alternate_names"])[0].Str("first_name") != "José" {
		t.Fatal("existing spelling replaced", person)
	}
}

func TestAppendNameFillsBlankNativePrimaryName(t *testing.T) {
	person := Object{"primary_name": map[string]any{"first_name": "", "surname_list": []any{map[string]any{"surname": ""}}}}
	name := Object{"first_name": "Ada", "surname_list": []any{map[string]any{"surname": "Byron"}}}
	path, err := AppendName(person, name)
	if err != nil || path != "primary_name" || person.Obj("primary_name").Str("first_name") != "Ada" || person["alternate_names"] != nil {
		t.Fatal("blank native primary name was not filled", path, person, err)
	}
}

func TestParentWalksAndCreatesAncestors(t *testing.T) {
	name := map[string]any{"citation_list": []any{}}
	record := Object{"primary_name": name, "bad": "text"}
	parent, key, err := record.parent("primary_name.citation_list", false)
	if err != nil || key != "citation_list" || reflect.ValueOf(map[string]any(parent)).Pointer() != reflect.ValueOf(name).Pointer() {
		t.Fatal(parent, key, err)
	}
	if parent, key, err := record.parent("note_list", false); err != nil || key != "note_list" || reflect.ValueOf(map[string]any(parent)).Pointer() != reflect.ValueOf(map[string]any(record)).Pointer() {
		t.Fatal(parent, key, err)
	}
	if parent, key, err := record.parent("missing.inner.list", false); err != nil || parent != nil || key != "list" || record["missing"] != nil {
		t.Fatal(parent, key, err, record)
	}
	if _, _, err := record.parent("bad.list", true); err == nil {
		t.Fatal("a non-object ancestor was accepted")
	}
	parent, key, err = record.parent("missing.inner.list", true)
	if err != nil || parent == nil || key != "list" {
		t.Fatal(parent, key, err)
	}
	parent[key] = []any{"h1"}
	if !reflect.DeepEqual(record["missing"], map[string]any{"inner": map[string]any{"list": []any{"h1"}}}) {
		t.Fatal(record)
	}
}

// Saved review hashes, item selectors and audit keys depend on these exact
// bytes: Encode's unescaped HTML and trailing newline, never json.Marshal's.
func TestDigestHashesEncodeBytes(t *testing.T) {
	value := Object{"b": "<x>&", "a": json.Number("9007199254740993")}
	const encoded = "ec6cc268e0c3dc102a6f4794be3b4cd71c38425329e6fddf77767feb2da0a928"
	if digest, err := Digest(value); err != nil || digest != encoded {
		t.Fatal(digest, err)
	}
	if selector, err := ItemSelector(value); err != nil || selector != "sha256:"+encoded {
		t.Fatal(selector, err)
	}
	if _, err := Digest(map[string]any{"bad": func() {}}); err == nil {
		t.Fatal("an unencodable value was digested")
	}
}
