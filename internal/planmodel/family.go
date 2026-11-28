package planmodel

import (
	"slices"

	"github.com/Loufe/grmps/internal/resource"
)

// FamilyMembershipTargets lists every reciprocal membership to check, in parent
// then child order. Saved and standalone plans use these same native positions.
func FamilyMembershipTargets(before, after resource.Object) []FamilyPerson {
	result := []FamilyPerson{}
	for _, list := range []string{"family_list", "parent_family_list"} {
		old, wanted := resource.ChildHandles(before), resource.ChildHandles(after)
		if list == "family_list" {
			old = []string{before.Str("father_handle"), before.Str("mother_handle")}
			wanted = []string{after.Str("father_handle"), after.Str("mother_handle")}
		}
		seen := map[string]bool{}
		for _, handle := range append(old, wanted...) {
			if handle == "" || seen[handle] {
				continue
			}
			seen[handle] = true
			result = append(result, FamilyPerson{Handle: handle, List: list, Present: slices.Contains(wanted, handle)})
		}
	}
	return result
}
