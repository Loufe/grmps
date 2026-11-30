package importplan

import (
	"math"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/Loufe/grmps/internal/resource"
)

type personName struct {
	display, exact, loose, given, surname string
}

func newPersonName(given, surname string) personName {
	return personName{
		display: strings.TrimSpace(given + " " + surname),
		exact:   normalized(given + " " + surname),
		loose:   looseName(given + " " + surname),
		given:   looseName(given), surname: looseName(surname),
	}
}

// These keys are only for candidate suggestions. Keep the original spelling in
// records and output: removing accents can collapse distinct names.
func looseName(text string) string {
	var out strings.Builder
	for _, r := range norm.NFD.String(cases.Fold().String(text)) {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case r == '\'' || r == '’':
			continue
		case r == 'đ': // Vietnamese D with stroke has no canonical decomposition.
			out.WriteRune('d')
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			out.WriteRune(r)
		default:
			out.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

type indexedName struct {
	name   personName
	person resource.Object
}
type personNameIndex struct {
	exact, loose   map[string][]int
	surnames       map[string][]int
	letters        map[rune][]string
	names          []indexedName
	surnameMatches map[string][]surnameMatch
}
type nameCandidate struct {
	person                  resource.Object
	similarity              float64
	sourceName, matchedName string
	reason                  string
}

type surnameMatch struct {
	surname string
	score   float32
}

// personNameVariants lists each distinct searchable form of a person's names:
// given, call and nickname forms, each with and without surname prefixes, so
// "Jan Berg" and "Jan van der Berg" both find prefix "van der" + "Berg".
func personNameVariants(person resource.Object) []personName {
	seen := map[string]bool{}
	variants := []personName{}
	names := append([]resource.Object{person.Obj("primary_name")}, resource.List(person["alternate_names"])...)
	for _, name := range names {
		bare, prefixed := []string{}, []string{}
		for _, surname := range resource.List(name["surname_list"]) {
			bare = append(bare, surname.Str("surname"))
			prefixed = append(prefixed, strings.TrimSpace(surname.Str("prefix")+" "+surname.Str("surname")))
		}
		for variant, given := range []string{name.Str("first_name"), name.Str("call"), name.Str("nick")} {
			if variant > 0 && given == "" {
				continue
			}
			for _, surname := range []string{strings.Join(bare, " "), strings.Join(prefixed, " ")} {
				n := newPersonName(given, surname)
				if n.loose == "" || seen[n.exact] {
					continue
				}
				seen[n.exact] = true
				variants = append(variants, n)
			}
		}
	}
	return variants
}

func indexPersonNames(people []resource.Object) *personNameIndex {
	index := &personNameIndex{exact: map[string][]int{}, loose: map[string][]int{}, surnames: map[string][]int{}, letters: map[rune][]string{}, surnameMatches: map[string][]surnameMatch{}}
	for _, person := range people {
		for _, n := range personNameVariants(person) {
			i := len(index.names)
			index.names = append(index.names, indexedName{n, person})
			index.exact[n.exact] = append(index.exact[n.exact], i)
			index.loose[n.loose] = append(index.loose[n.loose], i)
			if _, exists := index.surnames[n.surname]; !exists {
				runes := map[rune]bool{}
				for _, r := range n.surname {
					if unicode.IsLetter(r) && !runes[r] {
						index.letters[r] = append(index.letters[r], n.surname)
						runes[r] = true
					}
				}
			}
			index.surnames[n.surname] = append(index.surnames[n.surname], i)
		}
	}
	return index
}

func nameCandidates(index *personNameIndex, names []personName) []nameCandidate {
	best := map[string]nameCandidate{}
	for _, source := range names {
		possible := map[int]float32{}
		for _, i := range append(slices.Clone(index.exact[source.exact]), index.loose[source.loose]...) {
			possible[i] = 0
		}
		// Compare each distinct loose surname once per source surname. Common
		// surnames no longer repeat the same edit-distance work for every person.
		if source.given != "" && source.surname != "" {
			for _, match := range index.matchSurnames(source.surname) {
				for _, i := range index.surnames[match.surname] {
					possible[i] = match.score
				}
			}
		}
		for i, surname := range possible {
			target := index.names[i]
			score, reason := comparePersonNamesWithSurname(source, target.name, surname)
			if score == 0 {
				continue
			}
			handle := target.person.Str("handle")
			candidate := nameCandidate{target.person, score, source.display, target.name.display, reason}
			previous, exists := best[handle]
			if !exists || score > previous.similarity || score == previous.similarity && candidate.sourceName+"\x00"+candidate.matchedName < previous.sourceName+"\x00"+previous.matchedName {
				best[handle] = candidate
			}
		}
	}
	out := make([]nameCandidate, 0, len(best))
	for _, candidate := range best {
		out = append(out, candidate)
	}
	slices.SortFunc(out, func(a, b nameCandidate) int { return strings.Compare(a.person.Str("handle"), b.person.Str("handle")) })
	return out
}

// matchSurnames memoizes the qualifying pairs of each distinct source surname
// for the index's single matching run, so the memo is bounded by the input and
// a surname repeated anywhere in the collection is compared once. Letter
// postings preserve the previous lookup's candidate boundary, including
// numeric-only surname cases.
func (index *personNameIndex) matchSurnames(source string) []surnameMatch {
	if matches, ok := index.surnameMatches[source]; ok {
		return matches
	}
	seen := map[string]bool{}
	matches := []surnameMatch{}
	for _, r := range source {
		for _, surname := range index.letters[r] {
			if seen[surname] {
				continue
			}
			seen[surname] = true
			if score := namePartSimilarity(source, surname, false); score >= .90 {
				matches = append(matches, surnameMatch{surname, score})
			}
		}
	}
	index.surnameMatches[source] = matches
	return matches
}

func comparePersonNames(a, b personName) (float64, string) {
	return comparePersonNamesWithSurname(a, b, namePartSimilarity(a.surname, b.surname, false))
}

func comparePersonNamesWithSurname(a, b personName, surname float32) (float64, string) {
	if a.loose == "" || b.loose == "" {
		return 0, ""
	}
	if a.exact == b.exact {
		return 1, "name agrees"
	}
	if a.loose == b.loose {
		return .99, "name agrees after accent/punctuation normalization"
	}
	if a.given == "" || b.given == "" || a.surname == "" || b.surname == "" {
		return 0, ""
	}
	if surname < .90 {
		return 0, ""
	}
	// Align the shorter given-name list in order within the longer one. Any
	// name may be omitted, including a leading name when the other record uses
	// a middle name, but conflicting supplied names must not disappear in a
	// high score for a common first name and surname.
	short, long := strings.Fields(a.given), strings.Fields(b.given)
	if len(short) > len(long) {
		short, long = long, short
	}
	given, initials := float32(1), false
	position, first := 0, -1
	for _, name := range short {
		found := false
		for position < len(long) {
			score := namePartSimilarity(name, long[position], true)
			initial := initialAgrees(name, long[position])
			position++
			if score >= .88 {
				given = min(given, score)
				initials = initials || initial
				found = true
				if first < 0 {
					first = position - 1
				}
				break
			}
		}
		if !found {
			return 0, ""
		}
	}
	omitted := ""
	switch {
	case first > 0:
		given = min(given, .92)
		omitted = "; leading given names omitted"
	case len(short) != len(long):
		given = min(given, .94)
		omitted = "; middle names omitted"
	}
	reason := "given names and surname resemble (Jaro-Winkler)"
	if omitted != "" {
		reason = "given names and surname resemble" + omitted
	}
	if initials {
		reason = "given-name initials agree; surname resembles" + omitted
	}
	return math.Round(float64(min(given, surname))*1000) / 1000, reason
}

// Keep thresholds in float32 precision until the final score.
// Widening first would make a boundary score such as 0.90 compare below 0.90.
func namePartSimilarity(a, b string, initials bool) float32 {
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1
	}
	if initials && initialAgrees(a, b) {
		return .88
	}
	return jaroWinklerSimilarity(a, b)
}

func initialAgrees(a, b string) bool {
	ar, br := []rune(a), []rune(b)
	return a != b && len(ar) > 0 && len(br) > 0 && ar[0] == br[0] && (len(ar) == 1 || len(br) == 1)
}
