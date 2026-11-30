package importplan

import (
	"slices"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/resource"
)

func incomingPlaceName(record collection.Record) string {
	if record.Place != nil && record.Place.Name != "" {
		return record.Place.Name
	}
	return record.Label
}

func nativePlaceNames(place resource.Object) []string {
	var names []string
	if name := place.Obj("name").Str("value"); name != "" {
		names = append(names, name)
	}
	for _, name := range resource.List(place["alt_names"]) {
		if value := name.Str("value"); value != "" && !slices.Contains(names, value) {
			names = append(names, value)
		}
	}
	if len(names) == 0 && place.Str("title") != "" {
		names = append(names, place.Str("title"))
	}
	return names
}

// Match a supplied chain of jurisdictions against a native parent path. Native
// alternate names and dated parent alternatives can suggest a match, but still
// require explicit identity review. Missing source ancestors impose no guess
// about higher native jurisdictions. Cycles cannot establish agreement.
func placeHierarchyAgrees(snapshot *collection.Snapshot, source, handle string, places map[string]resource.Object) bool {
	type pair struct{ source, handle string }
	queue := []pair{{source, handle}}
	seen := map[pair]bool{}
	for len(queue) != 0 {
		current := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if seen[current] {
			continue
		}
		seen[current] = true
		record, err := snapshot.Get(current.source)
		native := places[current.handle]
		if err != nil || native == nil || !slices.ContainsFunc(nativePlaceNames(native), func(name string) bool { return normalized(name) == normalized(incomingPlaceName(*record)) }) {
			continue
		}
		var parents []string
		for _, link := range snapshot.Outgoing(record.Ref) {
			if link.Kind == "parent_place" {
				parents = append(parents, link.To)
			}
		}
		if len(parents) == 0 {
			return true
		}
		for _, parent := range parents {
			for _, nativeParent := range resource.List(native["placeref_list"]) {
				queue = append(queue, pair{parent, nativeParent.Str("ref")})
			}
		}
	}
	return false
}
