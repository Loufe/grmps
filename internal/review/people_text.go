package review

import (
	"fmt"
	"strconv"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (v PeopleResult) RenderText(p *output.Layout) {
	for i, profile := range v.Records {
		if i > 0 {
			p.Line()
		}
		p.Document(profile)
	}
	v.Completeness(p)
}

func (v PersonReview) RenderText(p *output.Layout) {
	p.Line(resource.PersonLabel(v.Summary))
	p.Fields(output.Field("Gender", v.Summary.Str("gender")), output.Field("Birth", v.vitalDate("birth")),
		output.Field("Death", v.vitalDate("death")), output.Field("Citations", v.Citations), output.Field("Uncited events", v.UncitedEvents))
	resource.CompleteListing(v.Names).Table(p, "Names", "", []string{"Name", "Type", "Nickname", "Citations", "Notes"}, reviewNameRow)
	resource.CompleteListing(v.Events).Table(p, "Events", "", []string{"ID", "Event", "Date", "Place", "Owner", "Role", "Primary vital", "Citations", "Notes"}, reviewEventRow)
	resource.CompleteListing(v.Families).Table(p, "Families", "", []string{"ID", "Role in family", "Relationship", "Father", "Mother", "Children", "Citations", "Child link citations"}, reviewFamilyRow)
	resource.NoteExcerpts(p, resource.CompleteListing(v.Notes), "")
	resource.TaskRows(p, v.Tasks, "Open tasks")
	if v.Findings != nil {
		p.Line("Audit:")
		p.Indent(func(p *output.Layout) { p.Document(*v.Findings) })
	}
}

// String labels each group's count, zeros included, so uncited parentage shows.
func (c citationCounts) String() string {
	return fmt.Sprintf("person %d, events %d, parentage %d, families %d", c.Person, c.Events, c.Parentage, c.Families)
}

func (v PersonReview) vitalDate(which string) string {
	for _, e := range v.Events {
		if e.Owner == v.Summary.Str("gramps_id") && e.Primary == which {
			return nativecode.TypeName(e.Date)
		}
	}
	return ""
}

func reviewNameRow(name nameRow) []string {
	kind := nativecode.TypeName(name.Type)
	if name.Primary {
		if kind == "" {
			kind = "Primary"
		} else {
			kind += " (primary)"
		}
	}
	return []string{name.Name, kind, nativecode.TypeName(name.Nickname), strconv.Itoa(name.Citations), strconv.Itoa(name.Notes)}
}

func reviewEventRow(event eventRow) []string {
	name, description := nativecode.TypeName(event.Type), nativecode.TypeName(event.Description)
	switch {
	case name == "":
		name = description
	case description != "" && name != description:
		name += " — " + description
	}
	citations := strconv.Itoa(event.CitationCount)
	if event.ReferenceCitations > 0 {
		citations = fmt.Sprintf("%d (%d event, %d participation)", event.CitationCount, event.Citations, event.ReferenceCitations)
	}
	return []string{event.GrampsID, name, nativecode.TypeName(event.Date), event.Place, event.Owner, nativecode.EventRole(event.Role),
		event.Primary, citations, strconv.Itoa(event.Notes)}
}

func reviewFamilyRow(family familyRow) []string {
	father, mother := family.Father, family.Mother
	childCitations := ""
	if ref := family.childReference; ref != nil {
		father = parentRelationship(father, ref.FatherRelationship)
		mother = parentRelationship(mother, ref.MotherRelationship)
		childCitations = strconv.Itoa(ref.ChildReferenceCitations)
	}
	return []string{family.GrampsID, family.Relation, nativecode.TypeName(family.Relationship), father, mother,
		strconv.Itoa(family.Children), strconv.Itoa(family.Citations), childCitations}
}

func parentRelationship(parent string, relationship any) string {
	if kind := nativecode.TypeName(relationship); parent != "" && kind != "" {
		return parent + " (" + kind + ")"
	}
	return parent
}
