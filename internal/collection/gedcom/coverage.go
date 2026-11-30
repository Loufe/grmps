package gedcom

import (
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
)

// Audit actual conversion after all cross-record relationships are resolved.
// A recognized parent does not imply its descendants or duplicate fields were
// converted. Native line ranges preserve every reported omission for review.
func (d *decoder) diagnose(n *node, path, owner string) {
	if path == "" {
		path = n.Tag
	} else {
		path += "." + n.Tag
	}
	if n.owner != "" {
		owner = n.owner
	}
	if !n.used {
		code := "unsupported_tag"
		if n.Level == 0 {
			code = "unknown_record"
		}
		d.b.Warn(code, "", owner, fmt.Sprintf("GEDCOM %s on line %d is unconverted; retained in native lines", path, n.Line))
	} else if n.hasText && !n.valueUsed {
		d.b.Warn("unconverted_value", "", owner, fmt.Sprintf("GEDCOM %s on line %d has an unconverted value; retained in native lines", path, n.Line))
	}
	for _, child := range n.Children {
		d.diagnose(child, path, owner)
	}
}

func nameType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "birth":
		return "Birth Name"
	case "married":
		return "Married Name"
	case "aka", "alias":
		return "Also Known As"
	default:
		// Preserve other supplied types as Gramps custom name types.
		return value
	}
}

func (d *decoder) date(n *node, owner string) *collection.Date {
	if n == nil {
		return nil
	}
	value, phrase := n.text(), n.value("PHRASE")
	if value != "" {
		decoded := collection.DecodeGEDCOMDate(value)
		if phrase != "" {
			d.b.Warn("date_phrase", "", owner, fmt.Sprintf("GEDCOM date PHRASE on line %d retained in native lines; review its interpretation", n.child("PHRASE").Line))
		}
		return &decoded
	}
	if phrase != "" {
		return &collection.Date{Raw: phrase, Kind: collection.DateKindText, Text: phrase}
	}
	return nil
}

func childRelationship(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "birth", "natural":
		return "Birth"
	case "adopted":
		return "Adopted"
	case "foster":
		return "Foster"
	case "step", "stepchild":
		return "Stepchild"
	case "sponsored":
		return "Sponsored"
	case "none":
		return "None"
	case "unknown", "":
		return "Unknown"
	case "sealing":
		return "GEDCOM sealing"
	default:
		return value
	}
}

func (d *decoder) childRelationships(child, person, family *node, owner string) *collection.ChildLink {
	link := &collection.ChildLink{Father: collection.ChildRelation{Type: "Birth"}, Mother: collection.ChildRelation{Type: "Birth"}}
	relations := map[string]*collection.ChildRelation{"frel": &link.Father, "mrel": &link.Mother}
	explicit, conflicts := map[string]string{}, map[string]bool{}
	set := func(field string, qualifier *node) {
		value := qualifier.text()
		relationship := childRelationship(value)
		if strings.TrimSpace(value) == "" {
			d.b.Warn("parentage", "", owner, fmt.Sprintf("GEDCOM empty %s on line %d; using Unknown pending review", qualifier.Tag, qualifier.Line))
		}
		if previous := explicit[field]; previous != "" && previous != relationship {
			conflicts[field] = true
			d.b.Warn("parentage_conflict", "", owner, fmt.Sprintf("GEDCOM conflicting %s qualifiers at line %d; using Unknown pending review of native lines", field, qualifier.Line))
		}
		explicit[field] = relationship
		if conflicts[field] {
			relationship = "Unknown"
		}
		relations[field].Type = relationship
	}
	qualifiers := func(n *node) {
		for _, pedigree := range n.children("PEDI") {
			set("frel", pedigree)
			set("mrel", pedigree)
		}
		for _, mapping := range []struct{ tag, field string }{{"_FREL", "frel"}, {"_MREL", "mrel"}} {
			for _, qualifier := range n.children(mapping.tag) {
				set(mapping.field, qualifier)
			}
		}
	}
	if person != nil {
		for _, parentFamily := range person.children("FAMC") {
			if parentFamily.Value == family.XRef {
				parentFamily.reference()
				qualifiers(parentFamily)
			}
		}
	}
	qualifiers(child)
	return link
}
