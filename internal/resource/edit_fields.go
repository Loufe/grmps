package resource

import (
	"slices"

	"github.com/Loufe/grmps/internal/resource/schema"
)

// EditFields names what the generic edit flags can reach in a record type:
// handle and link lists at dot-separated object paths, top-level attributes
// and any date field.
type EditFields struct {
	HandleLists, LinkLists []string
	Attributes, Dates      bool
}

// EditableFields reads t's EditFields from the pinned schema, so commands
// offer only the generic edits its records can hold. Lists are reported by
// field name, sorted.
func EditableFields(t Type) EditFields {
	root, err := schema.Record(t.Kind())
	if err != nil {
		panic("pinned " + t.Name + " schema: " + err.Error())
	}
	var fields EditFields
	seen := map[*schema.Node]bool{}
	var walk func(node *schema.Node, top bool)
	walk = func(node *schema.Node, top bool) {
		resolved, err := schema.Resolve(node)
		if err != nil || resolved.Type != "object" || resolved.ReadOnly || seen[resolved] {
			return
		}
		seen[resolved] = true
		for name, property := range resolved.Properties {
			if property.ReadOnly {
				continue
			}
			_, handles := editableHandleLists[name]
			_, links := editableLinkLists[name]
			switch {
			case handles:
				fields.HandleLists = appendUnique(fields.HandleLists, name)
			case links:
				fields.LinkLists = appendUnique(fields.LinkLists, name)
			case name == "attribute_list":
				fields.Attributes = fields.Attributes || top
			case name == "date":
				fields.Dates = true
			default:
				walk(property, false)
			}
		}
	}
	walk(root, true)
	slices.Sort(fields.HandleLists)
	slices.Sort(fields.LinkLists)
	return fields
}

func appendUnique(items []string, item string) []string {
	if slices.Contains(items, item) {
		return items
	}
	return append(items, item)
}
