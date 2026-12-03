package importplan

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// ReviewGroup counts the reviews one code acknowledges.
type ReviewGroup struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

// PreparationReviews groups the omissions and source changes an import preparation needs acknowledged.
type PreparationReviews struct {
	Omissions []ReviewGroup `json:"omissions"`
	Changes   []ReviewGroup `json:"changes"`
}

func (p Prepared) omissionReviews() []string {
	keys := []string{}
	seen := map[string]bool{}
	for _, issue := range p.Issues {
		if key := issue.Key(); !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	return keys
}

func reviewsByCode(required []string) map[string][]string {
	groups := map[string][]string{}
	for _, key := range required {
		code, _, _ := strings.Cut(key, ":")
		groups[code] = append(groups[code], key)
	}
	return groups
}

func groupReviews(required []string) []ReviewGroup {
	byCode := reviewsByCode(required)
	groups := []ReviewGroup{}
	for _, code := range slices.Sorted(maps.Keys(byCode)) {
		groups = append(groups, ReviewGroup{Code: code, Count: len(byCode[code])})
	}
	return groups
}

// resolveReviews expands only explicitly named codes. An exact key overlapping
// a code selection is a duplicate acknowledgement, never silently discarded.
func resolveReviews(required, accepted []string, kind string) ([]string, bool, error) {
	known := map[string]bool{}
	for _, key := range required {
		known[key] = true
	}
	byCode := reviewsByCode(required)
	seen := map[string]bool{}
	exact := []string{}
	bulk := false
	for _, value := range accepted {
		keys := []string{value}
		if !known[value] {
			if strings.Contains(value, ":") || len(byCode[value]) == 0 {
				return nil, bulk, fmt.Errorf("unknown %s review %q; use import prepare --dry-run and select a reported exact key or code", kind, value)
			}
			keys, bulk = byCode[value], true
		}
		for _, key := range keys {
			if seen[key] {
				return nil, bulk, fmt.Errorf("duplicate %s review %q (overlapping exact keys or codes)", kind, key)
			}
			seen[key] = true
			exact = append(exact, key)
		}
	}
	return exact, bulk, nil
}

// unacknowledged lists the required reviews that were not accepted;
// resolveReviews has already rejected unknown and duplicate keys.
func unacknowledged(required, accepted []string) []string {
	return slices.DeleteFunc(slices.Clone(required), func(key string) bool { return slices.Contains(accepted, key) })
}

// preparationReviewHash excludes acknowledgement flags and generated native
// handles. Counts, exact review contents and planned effects remain bound to
// the source selection, reviewed mapping and freshly inspected native records.
func preparationReviewHash(b collection.Bundle, m Mapping, p Prepared, groups PreparationReviews) (string, error) {
	mapping, err := planmodel.Hash(m)
	if err != nil {
		return "", err
	}
	bundle, err := BundleHash(b)
	if err != nil {
		return "", err
	}
	input := resource.Object{
		"bundle_sha256": bundle, "mapping_sha256": mapping,
		"issues": p.Issues, "comparison": p.Comparison, "operations": p.Operations,
		"guards": p.Guards, "corrections": p.Corrections, "review_groups": groups,
	}
	if len(p.CitationAliases) > 0 {
		input["citation_aliases"] = p.CitationAliases
	}
	return planmodel.Hash(input)
}
