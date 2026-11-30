package resource

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestRecursivePatchAndOrderedSetsPreserveStoredData(t *testing.T) {
	var before, input Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"handle":"p1","gramps_id":"I1","gender":2,"primary_name":{"first_name":"Maria","suffix":"Jr","future":{"number":9007199254740993}},"future":"keep"}`), &before))
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"primary_name":{"first_name":"Mary"}}`), &input))
	patch, err := MutationPatch(People, input, nil, []string{"primary_name.first_name=Mary Ann", "primary_name.first_name=Maria Anna", "gender=other"})
	if err != nil {
		t.Fatal(err)
	}
	after, err := ApplyPatch(People, before, patch)
	if err != nil {
		t.Fatal(err)
	}
	if after.Obj("primary_name").Str("first_name") != "Maria Anna" || after.Str("gender") != "3" || after.Obj("primary_name").Obj("future").Str("number") != "9007199254740993" || after.Str("future") != "keep" || after.Obj("primary_name").Str("suffix") != "Jr" {
		t.Fatalf("patch lost stored data or operation order: %v", after)
	}
	after.Obj("primary_name").Obj("future")["number"] = "changed"
	if before.Obj("primary_name").Obj("future").Str("number") != "9007199254740993" || input.Obj("primary_name").Str("first_name") != "Mary" {
		t.Fatal("mutation aliased its stored record or input")
	}
}

func TestMutationPatchComposesOwnedLayersByLeaf(t *testing.T) {
	input, err := DecodeMutationInput([]byte(`{"type":"Transcript","format":1,"private":true,"text":{"string":"Input","tags":[{"name":"fontsize","value":9007199254740993,"ranges":[[0,1]]}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	fields, err := DecodeMutationInput([]byte(`{"format":0,"private":false,"text":{"string":"Typed"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		sets []string
		want string
	}{
		{"typed", nil, "Typed"},
		{"ordered sets", []string{"text.string=First", "text.string=Last"}, "Last"},
	} {
		t.Run(test.name, func(t *testing.T) {
			patch, err := MutationPatch(Notes, input, fields, test.sets)
			if err != nil {
				t.Fatal(err)
			}
			tags := List(patch.Obj("text")["tags"])
			if patch.Str("type") != "Transcript" || patch.Str("format") != "0" || patch["private"] != false || patch.Obj("text").Str("string") != test.want || len(tags) != 1 || tags[0].Str("value") != "9007199254740993" {
				t.Fatal("composition lost a leaf, explicit zero/false or exact value", patch)
			}
			patch.Obj("text")["string"] = "Changed result"
			tags[0]["value"] = "Changed result"
			if input.Obj("text").Str("string") != "Input" || List(input.Obj("text")["tags"])[0].Str("value") != "9007199254740993" || fields.Obj("text").Str("string") != "Typed" {
				t.Fatal("result aliases caller input or typed fields", input, fields)
			}
		})
	}
	for _, test := range []struct {
		fields Object
		sets   []string
	}{
		{Object{"text": map[string]any{"tags": []any{}}}, nil},
		{fields, []string{"text.tags=[]"}},
	} {
		patch, err := MutationPatch(Notes, input, test.fields, test.sets)
		if err != nil || !reflect.DeepEqual(patch.Obj("text")["tags"], []any{}) || patch.Obj("text").Str("string") == "" {
			t.Fatal("explicit array replacement merged prior styles or erased text", patch, err)
		}
	}
	if _, err := MutationPatch(Notes, input, Object{"format": json.Number("2")}, nil); err == nil {
		t.Fatal("typed overrides bypassed schema validation")
	}
}

func TestFieldAssignmentsAndExplicitClears(t *testing.T) {
	for _, test := range []struct {
		kind              Type
		assignment, field string
		want              any
	}{
		{Sources, "title=1800", "title", "1800"},
		{Sources, "title=", "title", ""},
		{Sources, `title="line\ntext"`, "title", "line\ntext"},
		{Sources, "private=false", "private", false},
		{People, "citation_list=[]", "citation_list", []any{}},
	} {
		patch, err := MutationPatch(test.kind, nil, nil, []string{test.assignment})
		if err != nil || !reflect.DeepEqual(patch[test.field], test.want) {
			t.Fatalf("%s = %v, %v", test.assignment, patch, err)
		}
	}
	for _, assignment := range []string{"handle=p2", "private=yes", "primary_name.first_name=\"bad", "primary_name..first_name=x", "alternate_names.0.first_name=x", "_class=Person", "birth_ref_index=1", "profile={}", "primary_name.frist_name=typo", "given", "=empty"} {
		if _, err := MutationPatch(People, nil, nil, []string{assignment}); err == nil {
			t.Errorf("accepted invalid assignment %q", assignment)
		}
	}
	for _, invalid := range []string{"null", "[]", `{}` + `{}`, `{"x":1} trailing`} {
		if _, err := DecodeMutationInput([]byte(invalid)); err == nil {
			t.Errorf("accepted invalid object input %q", invalid)
		}
	}
}

func TestRetainedReferenceMetadataSurvivesListReplacement(t *testing.T) {
	var before Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"handle":"p1","event_ref_list":[{"ref":"e1","role":"Witness","note_list":["n1"],"future":{"label":"keep"}},{"ref":"e2","role":"Primary"}]}`), &before))
	patch, err := MutationPatch(People, nil, nil, []string{`event_ref_list=[{"ref":"e1","role":"Primary"}]`})
	if err != nil {
		t.Fatal(err)
	}
	after, err := ApplyPatch(People, before, patch)
	if err != nil {
		t.Fatal(err)
	}
	refs := List(after["event_ref_list"])
	if len(refs) != 1 || refs[0].Str("role") != "Primary" || refs[0].Obj("future").Str("label") != "keep" || !reflect.DeepEqual(refs[0]["note_list"], List(before["event_ref_list"])[0]["note_list"]) {
		t.Fatalf("retained metadata lost or removed link retained: %v", refs)
	}
	if field, err := MissingField(People, before, after); err != nil || field != "" {
		t.Fatalf("replacement dropped stored metadata at %s: %v", field, err)
	}
	if strings.Contains(string(mustJSON(t, patch)), "future") {
		t.Fatal("preserving metadata mutated the caller's patch")
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := Encode(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRepeatedReferenceTargetsRemainDistinct(t *testing.T) {
	var before Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"event_ref_list":[{"ref":"e1","role":"Primary","future":"first"},{"ref":"e1","role":"Witness","future":"second"}]}`), &before))
	after, err := ApplyPatch(People, before, Object{"gender": 1})
	if err != nil || !reflect.DeepEqual(before["event_ref_list"], after["event_ref_list"]) {
		t.Fatalf("scalar patch changed untouched links: %v, %v", after, err)
	}
	patch, err := MutationPatch(People, nil, nil, []string{`event_ref_list=[{"ref":"e1","role":"Primary"}]`})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyPatch(People, before, patch); err == nil || !strings.Contains(err.Error(), "multiple references") {
		t.Fatalf("ambiguous replacement lost metadata: %v", err)
	}
}

func TestGenericReplacementProtectsPrimaryEventIndexes(t *testing.T) {
	var before Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"e1","role":"Primary"},{"ref":"e2","role":"Witness"}]}`), &before))
	for _, list := range []string{`[]`, `[{"ref":"e2","role":"Witness"}]`, `[{"ref":"e1","role":"Witness"}]`} {
		patch, err := MutationPatch(People, nil, nil, []string{"event_ref_list=" + list})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ApplyPatch(People, before, patch); err == nil || !strings.Contains(err.Error(), "birth_ref_index") {
			t.Fatalf("replacement changed primary birth selection: %v", err)
		}
	}
	patch, _ := MutationPatch(People, nil, nil, []string{`event_ref_list=[{"ref":"e1","role":"Primary"},{"ref":"e3","role":"Witness"}]`})
	if _, err := ApplyPatch(People, before, patch); err != nil {
		t.Fatalf("replacement preserving the primary birth was rejected: %v", err)
	}
}

func TestApplyPatchValidatesOnlySuppliedFieldsOfRetainedLinks(t *testing.T) {
	var before Object
	// The stored parent date is malformed (a range with one dateval); the patch
	// keeps that link without touching its date.
	if err := jsoninput.Decode([]byte(`{"handle":"place1","placeref_list":[{"ref":"parent1","date":{"_class":"Date","calendar":0,"modifier":4,"quality":0,"dateval":[0,0,1800,false],"text":"","sortval":0,"newyear":0}},{"ref":"parent2"}]}`), &before); err != nil {
		t.Fatal(err)
	}
	patch := Object{"placeref_list": []any{map[string]any{"ref": "parent1"}}}
	after, err := ApplyPatch(Places, before, patch)
	if err != nil {
		t.Fatal("untouched retained date was validated as supplied input:", err)
	}
	refs := List(after["placeref_list"])
	if len(refs) != 1 || refs[0].Obj("date") == nil {
		t.Fatal("retained link lost its stored metadata", after)
	}
	if supplied := List(patch["placeref_list"]); len(supplied) != 1 || supplied[0]["date"] != nil {
		t.Fatal("caller patch was modified", patch)
	}
	refs[0]["private"] = true
	if List(patch["placeref_list"])[0]["private"] != nil {
		t.Fatal("result shares the caller patch")
	}
}

func TestWritablePathRefusesProtectedAndUnknownLevels(t *testing.T) {
	for _, path := range []string{"primary_name.citation_list", "event_ref_list", "attribute_list"} {
		if node, err := WritablePath(People, path); err != nil || node.Type != "array" {
			t.Fatal("editable path was refused", path, node, err)
		}
	}
	for _, path := range []string{"family_list", "handle", "primary_name.missing", "gender.value", "primary_name._class"} {
		if _, err := WritablePath(People, path); err == nil {
			t.Fatal("protected or unknown path was accepted", path)
		}
	}
	if _, err := WritablePath(Media, "path"); err == nil {
		t.Fatal("original-file identity was writable")
	}
	if _, err := WritableItemPath(People, "event_ref_list", "citation_list"); err != nil {
		t.Fatal(err)
	}
	if _, err := WritableItemPath(People, "event_ref_list", "unknown"); err == nil {
		t.Fatal("unknown item path was accepted")
	}
}
