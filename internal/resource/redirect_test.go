package resource

import "testing"

func TestRedirectNativeAndStyledReferencesPreservesOtherValues(t *testing.T) {
	record := Object{"source_handle": "old", "text": map[string]any{"string": "old stays in prose", "tags": []any{map[string]any{"name": "link", "value": "gramps://Source/handle/old", "ranges": []any{[]any{0, 3}}}}}, "attribute_list": []any{map[string]any{"type": "Research", "value": "old"}}, "future": map[string]any{"ref": "old"}}
	kind := Sources
	paths := ReferenceLocations(record, kind, "old")
	if len(paths) != 2 {
		t.Fatal("styled backlink missing", paths)
	}
	RedirectReferences(record, kind, "old", "new")
	if len(ReferenceLocations(record, kind, "old")) != 0 || len(ReferenceLocations(record, kind, "new")) != 2 || record.Obj("future").Str("ref") != "old" || record.Obj("text").Str("string") != "old stays in prose" || List(record["attribute_list"])[0].Str("value") != "old" {
		t.Fatal(record)
	}
}
