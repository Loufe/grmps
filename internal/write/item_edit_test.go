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

func TestOrderItemOwnsReusableOptions(t *testing.T) {
	t.Parallel()
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "people", `{"handle":"first","gramps_id":"I1","address_list":[]}`)
	fake.SeedJSON(t, "people", `{"handle":"second","gramps_id":"I2","address_list":[]}`)
	fake.SeedJSON(t, "citations", `{"handle":"citation","gramps_id":"C1"}`)
	input := resource.Object{"city": "Town", "citation_list": []any{"C1"}}
	original, _ := resource.Clone(input)
	options := ItemOrder{Kind: resource.People, List: "address_list", Input: input}
	runtime := NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	for _, ref := range []string{"I1", "I2"} {
		options.Ref = ref
		result, err := runtime.OrderItem(t.Context(), options)
		if err != nil || len(resource.List(result.Record["address_list"])) != 1 || !reflect.DeepEqual(input, original) {
			t.Fatal("context-based item insertion consumed caller options", result, input, err)
		}
	}
}
