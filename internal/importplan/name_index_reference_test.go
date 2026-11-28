package importplan

import (
	"slices"
	"strings"
	"unicode"

	"github.com/Loufe/grmps/internal/resource"
)

// Scan every name variant without postings or a cache. Shared scoring and name
// normalization are tested separately; this oracle checks candidate selection,
// metadata, deduplication and ordering independently of index optimizations.
func scanPersonNames(people []resource.Object) []indexedName {
	var names []indexedName
	for _, person := range people {
		for _, name := range personNameVariants(person) {
			names = append(names, indexedName{name, person})
		}
	}
	return names
}

func scanNameCandidates(targets []indexedName, names []personName) []nameCandidate {
	best := map[string]nameCandidate{}
	for _, source := range names {
		for _, target := range targets {
			// Fuzzy candidates require a shared surname letter; numeric-only
			// surnames qualify only through exact or normalized full names.
			sharedLetter := strings.ContainsFunc(source.surname, func(r rune) bool {
				return unicode.IsLetter(r) && strings.ContainsRune(target.name.surname, r)
			})
			if source.exact != target.name.exact && source.loose != target.name.loose && !sharedLetter {
				continue
			}
			score, reason := comparePersonNames(source, target.name)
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
