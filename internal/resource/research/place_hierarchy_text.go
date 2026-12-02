package research

import (
	"io"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (h Hierarchy) WriteText(w io.Writer) error {
	p := output.NewText(w)
	places := make(map[string]resource.Object, len(h.Nodes))
	for _, node := range h.Nodes {
		places[node.Str("handle")] = node
	}
	p.Section("Place hierarchy", h.Count, func(p *output.Layout) {
		if root := places[h.Root]; root != nil {
			p.Line(resource.PersonLabel(root))
		}
		links := make([][]string, 0, len(h.Links))
		for _, link := range h.Links {
			child, parent := places[link.Child], places[link.Parent]
			if child != nil && parent != nil {
				links = append(links, []string{resource.PersonLabel(child), resource.PersonLabel(parent), output.Date(link.Reference.Obj("date"))})
			}
		}
		p.Table([]string{"Place", "Within", "Date"}, links)
		if !h.Complete {
			p.Linef("Incomplete: %d unread beyond the hierarchy boundary. Increase --hierarchy-depth or --linked-limit.", len(h.Boundary))
		}
		if len(h.OtherParents) > 0 {
			p.Linef("Other parents of enclosed places, outside this hierarchy: %d.", len(h.OtherParents))
		}
	})
	return p.Err()
}
