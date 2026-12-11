package resource

import (
	"reflect"
	"testing"
)

func TestMoveItemRetainsObjectsAcrossDirectionAdjacentAndSelfMoves(t *testing.T) {
	kind := People
	original, err := DecodeMutationInput([]byte(`{"urls":[{"path":"a","future":9007199254740993},{"path":"b","private":true},{"path":"c","type":"Web"},{"path":"d","desc":"Final"}],"future":"owner"}`))
	if err != nil {
		t.Fatal(err)
	}
	items, _ := Items(kind, original, "urls")
	selectors := map[string]string{}
	for _, item := range items {
		selectors[item.Str("path")], err = ItemSelector(item)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ selected, before, after, want string }{
		{"a", "", "d", "bcda"}, {"d", "a", "", "dabc"},
		{"a", "b", "", "abcd"}, {"b", "", "a", "abcd"},
		{"c", "c", "", "abcd"}, {"c", "", "c", "abcd"},
		{"b", "d", "", "acbd"}, {"c", "", "a", "acbd"},
	} {
		t.Run(tc.selected+"/before="+tc.before+"/after="+tc.after, func(t *testing.T) {
			record, _ := Clone(original)
			move, err := PrepareItemMove(kind, "urls", selectors[tc.selected], ItemPosition{Before: selectors[tc.before], After: selectors[tc.after]})
			if err != nil {
				t.Fatal(err)
			}
			if err := move(t.Context(), nil, record); err != nil {
				t.Fatal(err)
			}
			moved, _ := Items(kind, record, "urls")
			for i, name := range tc.want {
				for _, item := range items {
					if item.Str("path") == string(name) && !reflect.DeepEqual(moved[i], item) {
						t.Fatal("moving reconstructed an object or changed evidence", moved, items)
					}
				}
			}
			if record.Str("future") != "owner" {
				t.Fatal("moving changed surrounding record metadata", record)
			}
		})
	}
}

func TestItemOrderRejectsStaleDuplicateAndProtectedTargetsWithoutChanges(t *testing.T) {
	kind := People
	item := Object{"path": "same"}
	selector, _ := ItemSelector(item)
	stale, _ := ItemSelector(Object{"path": "missing"})
	for _, tc := range []struct {
		body, selected string
		position       ItemPosition
	}{
		{`{"urls":[{"path":"same"},{"path":"same"}]}`, selector, ItemPosition{Before: selector}},
		{`{"urls":[{"path":"same"}]}`, stale, ItemPosition{Before: selector}},
		{`{"urls":[{"path":"same"}]}`, selector, ItemPosition{After: stale}},
	} {
		record, _ := DecodeMutationInput([]byte(tc.body))
		original, _ := Clone(record)
		move, err := PrepareItemMove(kind, "urls", tc.selected, tc.position)
		if err != nil {
			t.Fatal(err)
		}
		if err := move(t.Context(), nil, record); err == nil || !reflect.DeepEqual(record, original) {
			t.Fatal("unreviewed move mutated record", err, record)
		}
		insert, err := PrepareItemInsertion(kind, "urls", Object{"path": "new"}, nil, ItemPosition{Before: stale})
		if err != nil {
			t.Fatal(err)
		}
		if err := insert(t.Context(), nil, record); err == nil || !reflect.DeepEqual(record, original) {
			t.Fatal("stale insertion anchor mutated record", err, record)
		}
	}
	for _, kind := range []Type{People, Families} {
		if _, err := PrepareItemMove(kind, "event_ref_list", selector, ItemPosition{Before: selector}); err == nil {
			t.Fatal("event ordering bypassed dedicated workflow", kind.Name)
		}
	}
}

func TestInsertItemCreatesOptionalAncestorsAndOwnsInput(t *testing.T) {
	record := Object{"future": "owner"}
	input := Object{"surname": "Sample", "primary": false}
	insert, err := PrepareItemInsertion(People, "primary_name.surname_list", input, nil, ItemPosition{})
	if err != nil {
		t.Fatal(err)
	}
	input["surname"] = "changed"
	if err := insert(t.Context(), nil, record); err != nil {
		t.Fatal(err)
	}
	items, err := Items(People, record, "primary_name.surname_list")
	if err != nil || len(items) != 1 || items[0].Str("surname") != "Sample" || record.Str("future") != "owner" {
		t.Fatal("new item lost ownership or optional parent", record, err)
	}
}

func TestPrepareItemInsertionValidatesCompleteDates(t *testing.T) {
	value, _ := DecodeMutationInput([]byte(`{"city":"Town","date":{"modifier":0,"dateval":[1,1,1900,false,1,1,1901,false]}}`))
	if _, err := PrepareItemInsertion(People, "address_list", value, nil, ItemPosition{}); err == nil {
		t.Fatal("invalid complete address date was accepted")
	}
}
