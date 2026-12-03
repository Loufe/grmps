package resource

import (
	"encoding/json"
	"slices"
)

const FamilyEventLinkRepeated = "family-event-link-repeated"

// RepeatedFamilyEventLinks lists events linked to the same family as both
// Family and Primary, with exactly two references and no attached metadata.
// It accepts the rendered references and the native forms in write receipts.
func RepeatedFamilyEventLinks(family Object) []string {
	refs, _, err := family.ObjectsField("event_ref_list")
	if err != nil || len(refs) < 2 {
		return nil
	}
	type participation struct {
		count           int
		family, primary bool
	}
	byHandle := map[string]participation{}
	for _, ref := range refs {
		handle, ok := ref["ref"].(string)
		if !ok || handle == "" {
			return nil
		}
		part := byHandle[handle]
		part.count++
		if plainEventReference(ref) {
			switch familyEventRole(ref["role"]) {
			case "Family":
				part.family = true
			case "Primary":
				part.primary = true
			}
		}
		byHandle[handle] = part
	}
	var repeated []string
	for handle, part := range byHandle {
		if part.count == 2 && part.family && part.primary {
			repeated = append(repeated, handle)
		}
	}
	slices.Sort(repeated)
	return repeated
}

func plainEventReference(ref Object) bool {
	for field, value := range ref {
		switch field {
		case "ref", "role":
		case "_class":
			if value != "EventRef" {
				return false
			}
		case "private":
			if value != false {
				return false
			}
		case "attribute_list", "citation_list", "note_list":
			if list, ok := value.([]any); value != nil && (!ok || len(list) > 0) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func familyEventRole(value any) string {
	switch role := value.(type) {
	case string:
		return role
	case map[string]any:
		// Built-in role codes from Gramps gen/lib/eventroletype.py.
		if len(role) == 3 && role["_class"] == "EventRoleType" && role["string"] == "" {
			switch role["value"] {
			case json.Number("1"):
				return "Primary"
			case json.Number("8"):
				return "Family"
			}
		}
	}
	return ""
}
