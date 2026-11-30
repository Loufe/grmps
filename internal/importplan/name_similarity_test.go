package importplan

import (
	"math"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestPersonNameResemblance(t *testing.T) {
	for _, tc := range []struct {
		name, givenA, surnameA, givenB, surnameB string
		match                                    bool
	}{
		{"case and spaces", " Robert   Andrew ", "Examford", "ROBERT ANDREW", "EXAMFORD", true},
		{"accent", "José", "García", "Jose", "Garcia", true},
		{"Vietnamese", "Đỗ Văn", "Nguyễn", "Do Van", "Nguyen", true},
		{"canonical Unicode", "Jose\u0301", "Garci\u0301a", "José", "García", true},
		{"Unicode case folding", "Jürgen", "Straße", "Jurgen", "STRASSE", true},
		{"apostrophe", "Mary-Jane", "O’Connor", "Mary Jane", "OConnor", true},
		{"given transposition", "Martha", "Examford", "Marhta", "Examford", true},
		{"surname transposition", "Robert", "Examford", "Robert", "Examfrod", true},
		{"initial-letter typo", "Robert", "Examford", "Robert", "Fxamford", true},
		{"middle omitted", "Mary Claire Eleanor", "Wexford", "Mary Eleanor", "Wexford", true},
		{"initial", "Andrew Charles", "Examford", "A. Charles", "Examford", true},
		{"middle initial", "Robert Andrew", "Examford", "Robert A.", "Examford", true},
		{"same surname", "Richard", "Examford", "Andrew", "Examford", false},
		{"surname dominates full string", "Amy", "Longcommonsurname", "Eva", "Longcommonsurname", false},
		{"conflicting middle", "John Alan", "Smith", "John Peter", "Smith", false},
		{"reordered conflicting middle", "John Alan Peter", "Smith", "John Peter Alan", "Smith", false},
		{"short given", "Ann", "Examford", "Anna", "Examford", true},
		{"short given and surname", "Jon", "Ng", "John", "Ngo", true},
		{"different short given", "Ana", "Examford", "Ann", "Examford", false},
		{"different short surname", "Robert", "Li", "Robert", "Le", false},
		{"leading given omitted", "Mary Ann", "Examford", "Ann", "Examford", true},
		{"leading initial omitted", "J. Robert", "Examford", "Robert", "Examford", true},
		{"swapped given names", "John Alan", "Smith", "Alan John", "Smith", false},
		{"unmatched given", "Mary Ann", "Examford", "Ruth", "Examford", false},
		{"two different initials", "A", "Examford", "R", "Examford", false},
		{"no invented nickname", "Bob", "Examford", "Robert", "Examford", false},
		{"no surname fuzzy", "Martha", "", "Marhta", "", false},
		{"single name exact", "Martha", "", "Martha", "", true},
		{"surname only exact", "", "Examford", "", "Examford", true},
		{"empty", "", "", "", "", false},
		{"punctuation only", "?", "", "?", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			score, reason := comparePersonNames(newPersonName(tc.givenA, tc.surnameA), newPersonName(tc.givenB, tc.surnameB))
			if (score > 0) != tc.match || score > 1 || tc.match && reason == "" {
				t.Fatalf("score=%v reason=%q; want match=%v", score, reason, tc.match)
			}
			reverse, _ := comparePersonNames(newPersonName(tc.givenB, tc.surnameB), newPersonName(tc.givenA, tc.surnameA))
			if reverse != score {
				t.Fatalf("asymmetric scores: %v and %v", score, reverse)
			}
		})
	}
}

func TestOmittedGivenNamesLowerScore(t *testing.T) {
	full := newPersonName("Mary Claire Ann", "Examford")
	for _, tc := range []struct {
		given, reason string
		max           float64
	}{
		{"Mary Claire Ann", "name agrees", 1},
		{"Mary Ann", "given names and surname resemble; middle names omitted", .94},
		{"Claire Ann", "given names and surname resemble; leading given names omitted", .92},
		{"C. Ann", "given-name initials agree; surname resembles; leading given names omitted", .92},
	} {
		score, reason := comparePersonNames(full, newPersonName(tc.given, "Examford"))
		if score > tc.max || score < .88 || reason != tc.reason {
			t.Errorf("%s: score=%v reason=%q", tc.given, score, reason)
		}
	}
}

func TestExactNameIgnoresUnicodeFormAndCase(t *testing.T) {
	for _, pair := range [][2]personName{
		{newPersonName("Jose\u0301", "Garci\u0301a"), newPersonName("JOSÉ", "GARCÍA")},
		{newPersonName("Jürgen", "Straße"), newPersonName("JÜRGEN", "STRASSE")},
	} {
		if score, reason := comparePersonNames(pair[0], pair[1]); score != 1 || reason != "name agrees" {
			t.Errorf("%s / %s: score=%v reason=%q", pair[0].display, pair[1].display, score, reason)
		}
	}
}

func TestNamePartSimilarityReferenceValues(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want float64
	}{
		{"MARTHA", "MARHTA", .9611111111111111},
		{"DWAYNE", "DUANE", .84},
		{"DIXON", "DICKSONX", .8133333333333332},
		{"", "", 0},
		{"ABCD", "WXYZ", 0},
		{"АБВГДЕ", "АБГВДЕ", .9555555555555556},
	} {
		if got := namePartSimilarity(tc.a, tc.b, false); math.Abs(float64(got)-tc.want) > 1e-6 {
			t.Errorf("%q/%q: got %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestSurnameSimilarityThresholdUsesFloat32Precision(t *testing.T) {
	// The 0.90 boundary is represented as float32(0.8999999762).
	// It must still satisfy the surname threshold before widening for output.
	for _, tc := range []struct {
		surname string
		want    float64
	}{
		{"Mbrtha", .90},
		{"Mbctha", 0},
	} {
		score, _ := comparePersonNames(newPersonName("Robert", "Martha"), newPersonName("Robert", tc.surname))
		if score != tc.want {
			t.Errorf("surname %q: got %v, want %v", tc.surname, score, tc.want)
		}
	}
}

func TestNameIndexFindsSurnamePrefixesAndCallNames(t *testing.T) {
	people := []resource.Object{
		{"handle": "prefixed", "primary_name": map[string]any{"first_name": "Jan", "surname_list": []any{map[string]any{"prefix": "van der", "surname": "Berg"}}}},
		{"handle": "called", "primary_name": map[string]any{"first_name": "Johann Friedrich", "call": "Fritz", "surname_list": []any{map[string]any{"surname": "Schmidt"}}}},
	}
	index := indexPersonNames(people)
	for _, tc := range []struct {
		source              personName
		handle, matchedName string
	}{
		{newPersonName("Jan", "van der Berg"), "prefixed", "Jan van der Berg"},
		{newPersonName("Jan", "Van der Berg"), "prefixed", "Jan van der Berg"},
		{newPersonName("Jan", "Berg"), "prefixed", "Jan Berg"},
		{newPersonName("Fritz", "Schmidt"), "called", "Fritz Schmidt"},
	} {
		matches := nameCandidates(index, []personName{tc.source})
		if len(matches) != 1 || matches[0].person.Str("handle") != tc.handle || matches[0].similarity != 1 || matches[0].matchedName != tc.matchedName {
			t.Errorf("%s: %#v", tc.source.display, matches)
		}
	}
}

func TestNameIndexExplainsBestAliasAndKeepsNamesakes(t *testing.T) {
	person := func(handle, given, surname string) resource.Object {
		return resource.Object{"handle": handle, "primary_name": map[string]any{"first_name": given, "surname_list": []any{map[string]any{"surname": surname}}}}
	}
	a := person("a", "Robert Andrew", "Examford")
	a.Obj("primary_name")["nick"] = "Bob"
	b := person("b", "Robert Andrew", "Examford")
	c := person("c", "Robert Andrew", "Examford")
	c["alternate_names"] = []any{map[string]any{"first_name": "Bob", "surname_list": []any{map[string]any{"surname": "Examford"}}}}
	index := indexPersonNames([]resource.Object{c, b, a})
	aliases := nameCandidates(index, []personName{newPersonName("Bob", "Examford")})
	if len(aliases) != 2 || aliases[0].person.Str("handle") != "a" || aliases[1].person.Str("handle") != "c" || aliases[0].matchedName != "Bob Examford" || aliases[0].sourceName != "Bob Examford" || aliases[0].similarity != 1 {
		t.Fatal("explicit aliases lost or unexplained", aliases)
	}
	names := []personName{newPersonName("Robert", "Examford"), newPersonName("Robert Andrew", "Examford"), newPersonName("Robert Andrew", "Examford")}
	for range 20 {
		matches := nameCandidates(index, names)
		if len(matches) != 3 {
			t.Fatal("namesakes lost", matches)
		}
		for i, match := range matches {
			if match.person.Str("handle") != []string{"a", "b", "c"}[i] || match.similarity != 1 || match.sourceName != "Robert Andrew Examford" || match.matchedName != "Robert Andrew Examford" {
				t.Fatal("unstable or weaker name comparison selected", matches)
			}
		}
	}
}
