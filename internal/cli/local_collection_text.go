package cli

import (
	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type localPeoplePage struct {
	resource.Page[collection.PersonSummary]
}

func (r localPeoplePage) RenderText(p *output.Layout) {
	collection.RenderPeople(p, r.Records)
	r.Completeness(p)
}

func (b extractedBundle) RenderText(p *output.Layout) {
	p.Fields(output.Field("Bundle", b.Bundle))
	p.Document(b.BundleSummary)
}
