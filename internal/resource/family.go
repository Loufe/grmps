package resource

import (
	"fmt"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func familySummaryFields(record, profile Object) Object {
	parents := map[string]string{}
	for _, role := range []string{"father", "mother"} {
		parents[role] = profile.Obj(role).Str("name_display")
		if parents[role] == "" {
			parents[role] = record.Str(role + "_handle")
		}
	}
	children := []string{}
	for _, child := range List(profile["children"]) {
		children = append(children, child.Str("name_display"))
	}
	if len(children) == 0 {
		for _, child := range List(record["child_ref_list"]) {
			children = append(children, child.Str("ref"))
		}
	}
	relationship := record.Str("type")
	if relationship == "" {
		relationship = profile.Str("relationship")
	}
	return Object{"father": parents["father"], "mother": parents["mother"], "father_handle": record["father_handle"], "mother_handle": record["mother_handle"],
		"relationship": relationship, "marriage": eventText(profile.Obj("marriage")), "children": children, "child_references": record["child_ref_list"]}
}

// NewFamilyMembers builds the native family side of a new relationship.
// Handles and evidence must have been resolved before calling it.
func NewFamilyMembers(father, mother string, children []string, frel, mrel string, citations, notes []string) (Object, error) {
	if father != "" && father == mother {
		return nil, fmt.Errorf("a person cannot occupy both parent positions in the same family")
	}
	if citations == nil {
		citations = []string{}
	}
	if notes == nil {
		notes = []string{}
	}
	refs := []any{}
	seen := map[string]bool{}
	for _, child := range children {
		if child == "" || child == father || child == mother {
			return nil, fmt.Errorf("a family child needs a handle distinct from its parents")
		}
		if seen[child] {
			continue
		}
		seen[child] = true
		refs = append(refs, map[string]any{"_class": "ChildRef", "ref": child, "frel": frel, "mrel": mrel, "private": false, "citation_list": StringArray(citations), "note_list": StringArray(notes)})
	}
	return Object{"father_handle": father, "mother_handle": mother, "child_ref_list": refs}, nil
}

func ValidateFamilyParents(family Object) error {
	father, mother := family.Str("father_handle"), family.Str("mother_handle")
	if father != "" && father == mother {
		return fault.InvalidInput(fmt.Errorf("a person cannot occupy both parent positions in the same family"))
	}
	children, _, err := family.ObjectsField("child_ref_list")
	if err != nil {
		return fault.InvalidInput(err)
	}
	for _, child := range children {
		if ref := child.Str("ref"); ref != "" && (ref == father || ref == mother) {
			return fault.InvalidInput(fmt.Errorf("a person cannot be both parent and child in the same family"))
		}
	}
	return nil
}

// ChildPatch validates dedicated child-reference input while generic family
// patches continue to reject reciprocal fields.
func ChildPatch(input Object) (Object, error) {
	patch, err := Clone(input)
	if err != nil {
		return nil, err
	}
	if patch == nil {
		patch = Object{}
	}
	s, err := schema.Record(Families.Kind())
	if err != nil {
		return nil, err
	}
	list, err := schema.Resolve(s.Properties["child_ref_list"])
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(Families.Kind(), list.Items, map[string]any(patch), "child"); err != nil {
		return nil, err
	}
	// Child patches also select stored references, which the server never sees.
	if err := schema.KnownFields(Families.Kind(), list.Items, map[string]any(patch), "child"); err != nil {
		return nil, err
	}
	for _, field := range []string{"ref", "frel", "mrel"} {
		if value, exists := patch[field]; exists && value == "" {
			return nil, fmt.Errorf("child.%s cannot be empty", field)
		}
	}
	return patch, nil
}

func EditChild(family Object, action string, match, value Object) error {
	if action == "add" {
		var err error
		value, err = childAdditionValue(family, match, value)
		if err != nil {
			return err
		}
	}
	if err := EditLink(family, LinkOperation{Path: "child_ref_list", Action: action, Match: match, Value: value}); err != nil {
		return err
	}
	return ValidateFamilyParents(family)
}

// ChildHandles reads native child handles from a validated family record.
func ChildHandles(family Object) []string {
	handles := []string{}
	for _, child := range List(family["child_ref_list"]) {
		handles = append(handles, child.Str("ref"))
	}
	return handles
}

func childAdditionValue(family, match, value Object) (Object, error) {
	children, _, err := family.ObjectsField("child_ref_list")
	if err != nil {
		return nil, err
	}
	found, sameChild := false, false
	for _, child := range children {
		found = found || matchesLink(match, child)
		sameChild = sameChild || child.Str("ref") == value.Str("ref")
	}
	if found {
		return value, nil
	}
	if sameChild {
		return nil, fmt.Errorf("this child already has a different reference; use replace-child")
	}
	value, err = Clone(value)
	if err != nil {
		return nil, err
	}
	for _, field := range []string{"citation_list", "note_list"} {
		if value[field] == nil {
			value[field] = []any{}
		}
	}
	if value["private"] == nil {
		value["private"] = false
	}
	for _, field := range []string{"frel", "mrel"} {
		if value[field] == nil {
			value[field] = "Birth"
		}
	}
	return value, nil
}
