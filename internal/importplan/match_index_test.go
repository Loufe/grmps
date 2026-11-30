package importplan

import (
	"fmt"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestIndexedNamesRetainAllDistinctCandidates(t *testing.T) {
	a := resource.Object{"handle": "a", "primary_name": map[string]any{"first_name": "Alice", "surname_list": []any{map[string]any{"surname": "Example"}}}, "alternate_names": []any{map[string]any{"first_name": " ALICE ", "surname_list": []any{map[string]any{"surname": "Example"}}}}}
	b := resource.Object{"handle": "b", "primary_name": map[string]any{"first_name": "Mary"}, "alternate_names": []any{map[string]any{"first_name": "Alice", "surname_list": []any{map[string]any{"surname": "Example"}}}}}
	c := resource.Object{"handle": "c", "primary_name": map[string]any{"first_name": "Unrelated"}}
	people := nameCandidates(indexPersonNames([]resource.Object{a, b, c}), []personName{newPersonName("Alice", "Example"), newPersonName("Alice", "Example"), newPersonName("Mary", "")})
	handles := []string{}
	for _, person := range people {
		handles = append(handles, person.person.Str("handle"))
	}
	if !slices.Equal(handles, []string{"a", "b"}) {
		t.Fatal("candidates duplicated or lost", handles)
	}
	if selectedEvent(resource.Object{"event_ref_list": []any{map[string]any{"ref": "not-a-vital"}}}, "birth") != "" {
		t.Fatal("missing index selects first event")
	}
}

func BenchmarkNameCandidateLookup(b *testing.B) {
	for _, size := range []int{1000, 50000} {
		people := make([]resource.Object, size)
		for i := range people {
			people[i] = resource.Object{"handle": fmt.Sprint(i), "primary_name": map[string]any{"first_name": fmt.Sprintf("Person %d", i)}}
		}
		names := []personName{newPersonName(resource.NameText(people[size/2].Obj("primary_name")), "")}
		b.Run(fmt.Sprintf("indexed/%d", size), func(b *testing.B) {
			index := indexPersonNames(people)
			b.ResetTimer()
			for b.Loop() {
				if len(nameCandidates(index, names)) != 1 {
					b.Fatal("candidate lost")
				}
			}
		})
		b.Run(fmt.Sprintf("scan/%d", size), func(b *testing.B) {
			for b.Loop() {
				count := 0
				for _, person := range people {
					if names[0].exact == normalized(resource.NameText(person.Obj("primary_name"))) {
						count++
					}
				}
				if count != 1 {
					b.Fatal("candidate lost")
				}
			}
		})
	}
}
