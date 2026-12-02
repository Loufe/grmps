package resource

import (
	"io"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
)

func (v PersonGraphView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(graphTitle(v.Direction), "of", graphRootLabel(v))
	people := make([][]string, 0, len(v.Nodes))
	for _, node := range v.Nodes {
		people = append(people, []string{node.Str("gramps_id"), node.Str("name"), generationText(node["generation"])})
	}
	p.Section("People", v.Count, func(p *output.Layout) {
		p.Table([]string{"ID", "Name", "Generation"}, people)
	})
	links := make([][]string, 0, len(v.Edges))
	for _, edge := range v.Edges {
		links = append(links, []string{edge.FromID, edge.ToID, edge.Relation, nativecode.TypeName(edge.Relationship), nativecode.TypeName(edge.Role), edge.FamilyID})
	}
	p.Section("Links", len(links), func(p *output.Layout) {
		p.Table([]string{"From", "To", "Link", "Relationship", "Parent role", "Family"}, links)
	})
	graphBoundary(p, v.Complete, len(v.Boundary))
	return p.Err()
}

func graphTitle(direction string) string {
	switch direction {
	case "ancestors":
		return "Ancestors"
	case "descendants":
		return "Descendants"
	default:
		return "Relationships"
	}
}

func graphRootLabel(v PersonGraphView) string {
	if len(v.Nodes) > 0 {
		return PersonLabel(v.Nodes[0])
	}
	return v.RootID
}

func generationText(value any) string {
	if value, ok := value.(int); ok {
		return strconv.Itoa(value)
	}
	return scalarText(value)
}

func graphBoundary(p *output.Layout, complete bool, size int) {
	if !complete {
		p.Linef("Incomplete: boundary size %d. Increase --generations or --max-people to search further.", size)
	}
}

func (v RelationshipView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("From", PersonLabel(v.First)), output.Field("To", PersonLabel(v.Second)))
	if !v.Found {
		if v.Complete {
			p.Line("No recorded path found.")
		} else {
			p.Line("No recorded path found within the search limits.")
		}
		graphBoundary(p, v.Complete, len(v.Boundary))
		return p.Err()
	}
	p.Section("Path", len(v.Path)-1, func(p *output.Layout) {
		p.Line(PersonLabel(v.First))
		for _, step := range v.Path[1:] {
			link := step.GraphLink
			if link == nil {
				p.Line(PersonLabel(step.Person))
				continue
			}
			kind := strings.Join(slicesWithoutEmpty(link.Relation, nativecode.TypeName(link.Relationship), nativecode.TypeName(link.Role), link.FamilyID), ", ")
			p.Line("→", PersonLabel(step.Person), "("+kind+")")
		}
	})
	graphBoundary(p, v.Complete, len(v.Boundary))
	return p.Err()
}
