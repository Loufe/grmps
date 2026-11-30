package importplan

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestSurnameIndexMatchesFullScan(t *testing.T) {
	people := benchmarkNamePeople(1000)
	// Keep exact and normalized names whose given/surname boundaries differ,
	// names without surnames, and numeric-only surnames inside the oracle.
	for i, name := range []personName{
		newPersonName("Alice", ""), newPersonName("", "Examford"),
		newPersonName("Robert", "12345"), newPersonName("Robert", "12354"),
		newPersonName("Mary Jane", "Smith"), newPersonName("Mary", "Jane Smith"),
		newPersonName("Robert", "Martha"), newPersonName("Robert", "Mbrtha"),
	} {
		people = append(people, resource.Object{"handle": string(rune('a' + i)), "primary_name": map[string]any{"first_name": name.given, "surname_list": []any{map[string]any{"surname": name.surname}}}})
	}
	index, allNames := indexPersonNames(people), scanPersonNames(people)
	if len(index.names) < len(people) || len(index.surnames) < 50 {
		t.Fatal("fixture primary names or surname tail were not indexed")
	}
	queries := [][]personName{
		{newPersonName("Alice", "")}, {newPersonName("", "Examford")},
		{newPersonName("Robert", "12345")}, {newPersonName("Robert", "12354")},
		{newPersonName("Mary Jane", "Smith")}, {newPersonName("Mary", "Jane Smith")},
		{newPersonName("Bob", "Examford"), newPersonName("Robert", "Examford")},
		{newPersonName("Jose", "Garcia")}, {newPersonName("Jürgen", "Straße")},
		{newPersonName("Do Van", "Nguyen")}, {newPersonName("R A", "Fxamford")},
		{newPersonName("Robert", "Martha")}, {newPersonName("Robert", "Mbctha")},
		{newPersonName("Unrelated", "NoSuchSurname")}, {newPersonName("", "")},
	}
	for _, target := range allNames {
		queries = append(queries, []personName{target.name})
	}
	// Repeat every query on one index: memoized surname results must remain
	// immutable and equal to the full scan, including scores/reasons and tie breaks.
	for range 2 {
		for _, names := range queries {
			if got, want := nameCandidates(index, names), scanNameCandidates(allNames, names); !reflect.DeepEqual(got, want) {
				t.Fatalf("candidate mismatch for %#v: got %#v, want %#v", names, got, want)
			}
		}
	}
}
