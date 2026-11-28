package resource

import "testing"

func TestProjectionHandlesArrayOrderNullsAndParentSelection(t *testing.T) {
	record := Object{"items": []any{map[string]any{"name": "First", "extra": 1}, nil, map[string]any{"name": "Second", "extra": 2}}}
	projected, err := Project(record, []string{"items.name"})
	if err != nil {
		t.Fatal(err)
	}
	values := projected["items"].([]any)
	if len(values) != 3 || values[1] != nil || Object(values[0].(map[string]any)).Str("name") != "First" || len(values[0].(map[string]any)) != 1 {
		t.Fatal(projected)
	}
	for _, fields := range [][]string{{"items.name", "items"}, {"items", "items.name"}} {
		projected, err = Project(record, fields)
		if err != nil || len(projected["items"].([]any)[0].(map[string]any)) != 2 {
			t.Fatal(projected, err)
		}
	}
}
