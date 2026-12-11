package write

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestPreparedItemEditOwnsInputAndResolvesReferencesOnEachRun(t *testing.T) {
	t.Parallel()
	item := resource.Object{"first_name": "Example"}
	selector, err := resource.ItemSelector(item)
	if err != nil {
		t.Fatal(err)
	}
	options := ItemEdit{
		Kind: resource.People, Ref: "I1", List: "alternate_names", Selector: selector,
		Input: resource.Object{"citation_list": []any{"C1"}},
		Adds:  []string{"note_list=N1"},
	}
	run, err := options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	options.Input["citation_list"].([]any)[0] = "C2"
	options.Adds[0] = "note_list=N2"
	for _, prefix := range []string{"first", "second"} {
		fake := grampsfake.New(t)
		fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","alternate_names":[{"first_name":"Example"}]}`)
		fake.Seed(t, "citations", resource.Object{"handle": prefix + "-citation", "gramps_id": "C1"})
		fake.Seed(t, "notes", resource.Object{"handle": prefix + "-note", "gramps_id": "N1"})
		runtime := NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
		result, err := run(t.Context(), runtime)
		if err != nil {
			t.Fatal(err)
		}
		selected := resource.List(result.Record["alternate_names"])[0]
		if !reflect.DeepEqual(selected["citation_list"], []any{prefix + "-citation"}) ||
			!reflect.DeepEqual(selected["note_list"], []any{prefix + "-note"}) {
			t.Fatalf("prepared edit used changed inputs or a prior tree's handles: %v", selected)
		}
	}
}

func TestPreparedItemInsertionOwnsInputAndResolvesReferencesOnEachRun(t *testing.T) {
	t.Parallel()
	options := ItemOrder{
		Kind: resource.People, Ref: "I1", List: "address_list",
		Input: resource.Object{"city": "Town", "citation_list": []any{"C1"}},
	}
	run, err := options.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	options.Input["citation_list"].([]any)[0] = "C2"
	for _, handle := range []string{"first-citation", "second-citation"} {
		fake := grampsfake.New(t)
		fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","address_list":[]}`)
		fake.Seed(t, "citations", resource.Object{"handle": handle, "gramps_id": "C1"})
		runtime := NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
		result, err := run(t.Context(), runtime)
		if err != nil {
			t.Fatal(err)
		}
		items := resource.List(result.Record["address_list"])
		if len(items) != 1 || !reflect.DeepEqual(items[0]["citation_list"], []any{handle}) {
			t.Fatal("prepared insertion used changed input or a prior tree's handle", items)
		}
	}
}
