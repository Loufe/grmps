package resource

import (
	"fmt"

	"github.com/Loufe/grmps/internal/fault"
)

// ReorderChildReferences preserves the complete stored references and requires
// an order that accounts for every existing child.
func ReorderChildReferences(family Object, handles []string) error {
	children, _, err := family.ObjectsField("child_ref_list")
	if err != nil {
		return err
	}
	if len(handles) != len(children) {
		return fault.InvalidInput(fmt.Errorf("supply all %d current children", len(children)))
	}
	refs := make(map[string]Object, len(children))
	for _, child := range children {
		handle := child.Str("ref")
		if refs[handle] != nil {
			return fault.Ambiguous(fmt.Errorf("child %s has multiple links to the family", handle))
		}
		refs[handle] = child
	}
	ordered := make([]any, 0, len(handles))
	for _, handle := range handles {
		child := refs[handle]
		if child == nil {
			return fault.InvalidInput(fmt.Errorf("child %s is missing from the family or repeated in the requested order", handle))
		}
		ordered = append(ordered, child)
		delete(refs, handle)
	}
	family["child_ref_list"] = ordered
	return nil
}
