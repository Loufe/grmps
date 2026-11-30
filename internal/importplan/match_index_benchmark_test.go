package importplan

import (
	"fmt"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func benchmarkNamePeople(size int) []resource.Object {
	given := []string{"Robert", "Mary", "Andrew", "Martha", "José", "Jürgen", "Alice", "Richard", "Đỗ Văn", "Eleanor", "William", "Claire", "Anne", "Charles", "Peter", "Jane"}
	surnames := []string{"Examford", "Wexford", "García", "Straße", "Nguyễn", "O’Connor", "Smith", "Jones", "Williams", "Taylor", "Brown", "Wilson", "Evans", "Thomas", "Roberts", "Johnson"}
	people := make([]resource.Object, size)
	for i := range people {
		surname := surnames[(i/len(given))%len(surnames)]
		first := fmt.Sprintf("%s %c", given[i%len(given)], 'A'+rune(i/(len(given)*len(surnames))%26))
		if i%10 == 0 {
			starts := []string{"Al", "Bar", "Cor", "Dan", "El", "Fal", "Gar", "Har", "Kel", "Mar"}
			ends := []string{"ford", "well", "field", "ton", "ham", "ley", "stone", "brook", "man", "sen"}
			surname = starts[(i/10)%len(starts)] + ends[(i/100)%len(ends)]
		}
		if i%7 == 0 {
			r := []rune(surname)
			r[len(r)-2], r[len(r)-1] = r[len(r)-1], r[len(r)-2]
			surname = string(r)
		}
		name := map[string]any{"first_name": first, "surname_list": []any{map[string]any{"surname": surname}}}
		person := resource.Object{"handle": fmt.Sprint(i), "primary_name": name}
		if i%11 == 0 {
			name["nick"] = "Bob"
			person["alternate_names"] = []any{map[string]any{"first_name": "Robert", "surname_list": []any{map[string]any{"surname": "Examford"}}}}
		}
		people[i] = person
	}
	return people
}

func BenchmarkSurnameCandidateLookup(b *testing.B) {
	for _, size := range []int{1000, 10000, 50000} {
		people := benchmarkNamePeople(size)
		b.Run(fmt.Sprintf("build/%d", size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				indexPersonNames(people)
			}
		})
		for _, selected := range []int{1, size / 4} {
			queries := make([][]personName, selected)
			for i := range queries {
				name := people[(i*4)%size].Obj("primary_name")
				surname := resource.List(name["surname_list"])[0].Str("surname")
				switch i % 3 {
				case 0:
					r := []rune(surname)
					r[len(r)-2], r[len(r)-1] = r[len(r)-1], r[len(r)-2]
					queries[i] = []personName{newPersonName(name.Str("first_name"), string(r))}
				case 1:
					queries[i] = []personName{newPersonName(name.Str("first_name"), surname), newPersonName("J", surname)}
				case 2:
					queries[i] = []personName{newPersonName("Unrelated", fmt.Sprintf("NoSuchSurname%d", i))}
				}
			}
			for _, cold := range []bool{true, false} {
				mode := "warm"
				if cold {
					mode = "first-pass"
				}
				b.Run(fmt.Sprintf("indexed-%s/%d/selected-%d", mode, size, selected), func(b *testing.B) {
					index := indexPersonNames(people)
					if !cold {
						for _, query := range queries {
							nameCandidates(index, query)
						}
					}
					b.ReportAllocs()
					for b.Loop() {
						if cold {
							b.StopTimer()
							clear(index.surnameMatches)
							b.StartTimer()
						}
						for _, query := range queries {
							nameCandidates(index, query)
						}
					}
				})
			}
		}
	}
}
