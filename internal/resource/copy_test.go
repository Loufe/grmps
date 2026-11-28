package resource

import (
	"encoding/json"
	"math"
	"reflect"
	"strconv"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestCloneOwnsNestedRecordValues(t *testing.T) {
	var original Object
	if err := jsoninput.Decode([]byte(`{"future":{"large":9007199254740993,"decimal":1.234567890123456789,"null":null,"empty":[],"entries":[{"value":"original"}]},"handles":["old"]}`), &original); err != nil {
		t.Fatal(err)
	}
	copy, err := Clone(original)
	if err != nil || !reflect.DeepEqual(copy, original) {
		t.Fatal(copy, err)
	}
	copy.Obj("future")["added"] = true
	List(copy.Obj("future")["entries"])[0]["value"] = "changed"
	copy["handles"].([]any)[0] = "new"
	if _, exists := original.Obj("future")["added"]; exists || List(original.Obj("future")["entries"])[0].Str("value") != "original" || original["handles"].([]any)[0] != "old" {
		t.Fatal("copy shares mutable values", original)
	}
	if copy.Obj("future").Str("decimal") != "1.234567890123456789" {
		t.Fatal("decimal precision was lost")
	}
}

func TestClonePreservesNilEmptyAndBuilderJSON(t *testing.T) {
	if copy, err := Clone(nil); err != nil || copy != nil {
		t.Fatal(copy, err)
	}
	if copy, err := Clone(Object{}); err != nil || copy == nil || len(copy) != 0 {
		t.Fatal(copy, err)
	}
	built := Object{"nil_map": map[string]any(nil), "nil_array": []any(nil), "empty_map": map[string]any{}, "empty_array": []any{}, "empty_number": json.Number(""), "nested": Object{"objects": []Object{{"number": int64(9007199254740993)}}, "strings": []string{"x"}, "ranges": [][]int{{0, 2}}, "float": float64(0.25)}}
	body, err := Encode(built)
	if err != nil {
		t.Fatal(err)
	}
	var canonical Object
	if err := jsoninput.Decode(body, &canonical); err != nil {
		t.Fatal(err)
	}
	copy, err := Clone(built)
	if err != nil || !reflect.DeepEqual(canonical, copy) {
		t.Fatal("builder JSON changed", canonical, copy, err)
	}
	if _, present := copy["missing"]; present {
		t.Fatal("missing field was introduced")
	}
}

func TestCloneRejectsInvalidJSONValues(t *testing.T) {
	for _, value := range []any{make(chan int), json.Number("true"), json.Number("NaN"), math.NaN(), math.Inf(1)} {
		if _, err := Clone(Object{"invalid": value}); err == nil {
			t.Fatalf("accepted %T %v", value, value)
		}
	}
	cycle := Object{}
	cycle["self"] = cycle
	if _, err := Clone(cycle); err == nil {
		t.Fatal("cyclic record accepted")
	}
}

func FuzzValidNumberMatchesEncodingJSON(f *testing.F) {
	for _, seed := range []string{"0", "-0", "12", "01", "-", "1.", "1.5", ".5", "1e", "1e+", "1E-07", "9007199254740993", "1.234567890123456789", "+1", "1 ", "0x10", "NaN", "Infinity", "1e1.5", "--1"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if text == "" {
			return // json.Number("") encodes as 0; Clone normalizes it separately.
		}
		_, err := json.Marshal(json.Number(text))
		if validNumber(text) != (err == nil) {
			t.Fatalf("validNumber(%q) = %v, encoding/json error %v", text, validNumber(text), err)
		}
	})
}

func BenchmarkCloneRecord(b *testing.B) {
	refs := make([]any, 100)
	for i := range refs {
		refs[i] = map[string]any{"ref": "event" + strconv.Itoa(i), "role": "Primary", "future": map[string]any{"large": json.Number("9007199254740993"), "tags": []any{"retained"}}}
	}
	record := Object{"handle": "person", "primary_name": map[string]any{"first_name": "Name", "surname_list": []any{map[string]any{"surname": "Surname"}}}, "event_ref_list": refs}
	b.Run("recursive", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := Clone(record); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("json-roundtrip", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			body, err := Encode(record)
			if err != nil {
				b.Fatal(err)
			}
			var copy Object
			if err := jsoninput.Decode(body, &copy); err != nil {
				b.Fatal(err)
			}
		}
	})
}
