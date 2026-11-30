package resource

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
)

func TestLinkConstructionOwnsCanonicalValues(t *testing.T) {
	input := Object{"ref": "M1", "rect": []int{1, 2, 98, 99}, "future": map[string]any{"number": json.Number("9007199254740993"), "null": nil, "empty": []any{}}}
	op, err := NewLinkOperation(People, "add", "media_list", input)
	if err != nil {
		t.Fatal(err)
	}
	canonicalRect := []any{json.Number("1"), json.Number("2"), json.Number("98"), json.Number("99")}
	wantMatch := Object{"ref": "M1", "rect": canonicalRect}
	wantValue := Object{"ref": "M1", "rect": canonicalRect, "future": map[string]any{"number": json.Number("9007199254740993"), "null": nil, "empty": []any{}}}
	if op.Path != "media_list" || op.Action != "add" || op.Target != Media || !reflect.DeepEqual(op.Match, wantMatch) || !reflect.DeepEqual(op.Value, wantValue) {
		t.Fatal("constructed link lost native values or identity", op)
	}
	input.Obj("future")["number"] = json.Number("7")
	input["rect"].([]int)[0] = 10
	if op.Value.Obj("future").Str("number") != "9007199254740993" || op.Value["rect"].([]any)[0] != json.Number("1") {
		t.Fatal("constructed link borrows caller containers", op)
	}
	op.Match["rect"].([]any)[0] = json.Number("11")
	if op.Value["rect"].([]any)[0] != json.Number("1") {
		t.Fatal("match and value share mutable containers")
	}
}

func TestLinkConstructionRefusesUnsafePathsAndSelectors(t *testing.T) {
	_, err := NewLinkOperation(People, "add", "future.media_list", Object{"ref": "M1"})
	if err == nil || !strings.Contains(err.Error(), `unknown or non-object field path "future.media_list"`) {
		t.Fatal("unknown path bypassed explicit path validation", err)
	}
	for _, path := range []string{"primary_name.future.media_list", "family_list"} {
		if _, err := NewLinkOperation(People, "add", path, Object{"ref": "M1"}); err == nil {
			t.Fatal("unsupported path accepted", path)
		}
	}
	for _, input := range []Object{nil, {}, {"match": map[string]any{"ref": "I1", "typo": true}, "value": map[string]any{"private": true}}} {
		if _, err := NewLinkOperation(People, "replace", "person_ref_list", input); err == nil {
			t.Fatal("unsafe replacement accepted", input)
		}
	}
}

func TestLinkConstructionLeavesBuilderErrorsUnclassified(t *testing.T) {
	for _, value := range []any{struct{ Label string }{Label: "Synthetic"}, [4]int{0, 0, 100, 100}, []float64{1, 2}, map[string]string{"label": "Synthetic"}} {
		_, err := NewLinkOperation(People, "add", "media_list", Object{"ref": "M1", "future": value})
		if err == nil || !strings.Contains(err.Error(), "unsupported record JSON value") {
			t.Fatalf("unsupported Go builder value %T did not fail cloning: %v", value, err)
		}
		var classified *fault.Error
		if errors.As(err, &classified) {
			t.Fatalf("Go builder error %T was classified as %s", value, classified.Code)
		}
	}
}
