package write

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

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
