package research

import (
	"io"
	"slices"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (v PersonView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(resource.PersonLabel(v.Summary))
	p.Fields(output.Field("Gender", v.Summary.Str("gender")),
		output.Field("Birth", v.vitalDate("birth")), output.Field("Death", v.vitalDate("death")))
	if v.PersonNames != nil {
		v.writeText(p)
	}
	if len(v.ExternalIDs) > 0 {
		rowsOf(p, "External IDs", v.ExternalIDs, []string{"Type", "Value"}, func(id PersonExternalID) []string {
			return []string{id.Type, id.Value}
		})
	}
	if v.Events != nil {
		eventReferences(p, *v.Events)
	}
	if v.Families != nil {
		personFamilies(p, *v.Families)
	}
	if v.Evidence != nil {
		evidenceText(p, *v.Evidence, "Evidence")
	}
	if v.Notes != nil {
		resource.NoteExcerpts(p, *v.Notes, moreLinks)
	}
	return p.Err()
}

func (v PersonView) vitalDate(which string) string {
	if v.Events != nil {
		for _, r := range v.Events.Records {
			if r.Primary == which && r.Event != nil {
				return r.Event.Summary.Str("date")
			}
		}
	}
	return ""
}

func (v PersonNames) writeText(p *output.Layout) {
	p.Fields(output.Field("Primary name", output.Join(" — ", v.PrimaryName.Name, nativecode.TypeName(v.PrimaryName.Type))))
	p.Indent(func(p *output.Layout) { writeAnnotations(p, v.PrimaryName.Annotations) })
	rowsOf(p, "Alternate names", v.AlternateNames, []string{"Name", "Type"}, func(name NameView) []string {
		return []string{name.Name, nativecode.TypeName(name.Type)}
	})
	for _, name := range v.AlternateNames {
		annotationDetails(p, name.Name, name.Annotations)
	}
}

func annotationDetails(p *output.Layout, label string, details Annotations) {
	if hasAnnotations(details) {
		p.Indent(func(p *output.Layout) {
			p.Line(label + ":")
			p.Indent(func(p *output.Layout) { writeAnnotations(p, details) })
		})
	}
}

const moreLinks = "Increase --linked-limit or use --linked-limit 0."

func eventReferences(p *output.Layout, listing resource.Listing[LinkedReference]) {
	headers := append(slices.Clone(eventColumns), "Role", "Primary vital")
	listing.RenderText(p, "Events", moreLinks, headers, func(ref LinkedReference) []string {
		return append(eventTextRow(ref.Event), nativecode.EventRole(ref.Reference["role"]), ref.Primary)
	})
	for _, ref := range listing.Records {
		if ref.Event != nil {
			annotationDetails(p, "Event "+ref.Event.Summary.Str("gramps_id"), ref.Event.Annotations)
			annotationDetails(p, "Participation in "+ref.Event.Summary.Str("gramps_id"), ref.Annotations)
		}
	}
}

func childReferences(p *output.Layout, listing resource.Listing[LinkedReference]) {
	listing.RenderText(p, "Children", moreLinks, []string{"ID", "Name", "Father relationship", "Mother relationship"}, func(ref LinkedReference) []string {
		return []string{ref.Person.Str("gramps_id"), ref.Person.Str("name"), nativecode.TypeName(ref.Reference["frel"]), nativecode.TypeName(ref.Reference["mrel"])}
	})
	for _, ref := range listing.Records {
		annotationDetails(p, resource.PersonLabel(ref.Person), ref.Annotations)
	}
}

func personFamilies(p *output.Layout, listing resource.Listing[PersonFamily]) {
	listing.RenderText(p, "Families", moreLinks, []string{"ID", "Role in family", "Relationship", "Marriage", "Father", "Mother"}, personFamilyRow)
	for _, family := range listing.Records {
		if len(family.Children) == 0 && len(family.Events) == 0 && !hasAnnotations(family.Annotations) {
			continue
		}
		p.Indent(func(p *output.Layout) {
			p.Linef("Family %s:", family.Summary.Str("gramps_id"))
			p.Indent(func(p *output.Layout) { family.writeLinks(p) })
		})
	}
}

func personFamilyRow(family PersonFamily) []string {
	s := family.Summary
	role := "Partner"
	if family.ParentFamily {
		role = "Child"
	}
	return []string{s.Str("gramps_id"), role, s.Str("relationship"), s.Str("marriage"),
		output.Join(" ", resource.PersonLabel(family.Father), s.Str("father")),
		output.Join(" ", resource.PersonLabel(family.Mother), s.Str("mother"))}
}

func (family PersonFamily) writeLinks(p *output.Layout) {
	if len(family.Children) > 0 {
		childReferences(p, resource.CompleteListing(family.Children))
	}
	if len(family.Events) > 0 {
		eventReferences(p, resource.CompleteListing(family.Events))
	}
	writeAnnotations(p, family.Annotations)
}
