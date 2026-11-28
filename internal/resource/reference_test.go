package resource

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestReferenceWalksResolveStrictlyAndCollectLeniently(t *testing.T) {
	lookup := NewLookup(nil)
	for kind, record := range map[Type]Object{
		Citations: {"handle": "c1", "gramps_id": "C1"},
		Events:    {"handle": "e1", "gramps_id": "E1"},
		Places:    {"handle": "pl1", "gramps_id": "P1"},
	} {
		if err := lookup.Remember(kind, record); err != nil {
			t.Fatal(err)
		}
	}
	input := Object{
		"citation_list":  []any{"C1"},
		"event_ref_list": []any{map[string]any{"ref": "E1", "citation_list": []any{"C1"}}, "skipped"},
		"nested":         map[string]any{"place": "P1"},
		"text":           "C1",
	}
	visited := []string{}
	if err := VisitReferences(input, Type{}, func(kind Type, ref string) error {
		visited = append(visited, kind.Name+":"+ref)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"citations:C1", "citations:C1", "events:E1", "places:P1"}; !reflect.DeepEqual(visited, want) {
		t.Fatalf("visited %v, want %v", visited, want)
	}
	if err := ResolveReferences(context.Background(), lookup, input, Type{}); err != nil {
		t.Fatal(err)
	}
	want := Object{
		"citation_list":  []any{"c1"},
		"event_ref_list": []any{map[string]any{"ref": "e1", "citation_list": []any{"c1"}}, "skipped"},
		"nested":         map[string]any{"place": "pl1"},
		"text":           "C1",
	}
	if !reflect.DeepEqual(input, want) {
		t.Fatalf("resolved %v, want %v", input, want)
	}
	for _, test := range []struct {
		input Object
		err   string
	}{
		{Object{"citation_list": "C1"}, "citation_list must be a handle list"},
		{Object{"citation_list": []any{"C1", 7}}, "citation_list[1] needs an ID or handle"},
		{Object{"place": 7}, "place needs a target ID or handle"},
		{Object{"event_ref_list": []any{map[string]any{"role": "Primary"}}}, "event_ref_list[0].ref needs a target ID or handle"},
	} {
		collected := 0
		if err := VisitReferences(test.input, Type{}, func(Type, string) error { collected++; return nil }); err != nil || collected > 1 {
			t.Fatalf("lenient walk of %v: %d, %v", test.input, collected, err)
		}
		if err := ResolveReferences(context.Background(), lookup, test.input, Type{}); err == nil || !strings.Contains(err.Error(), test.err) {
			t.Fatalf("strict walk of %v: %v, want %q", test.input, err, test.err)
		}
	}
}
