package cli

import (
	"io"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type localPeoplePage struct {
	resource.Page[collection.PersonSummary]
}

func (r localPeoplePage) WriteText(w io.Writer) error {
	p := output.NewText(w)
	collection.RenderPeople(p, r.Records)
	r.Completeness(p, "use --all to read all matches")
	return p.Err()
}

func (b extractedBundle) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Bundle", b.Bundle))
	p.Document(b.BundleSummary)
	return p.Err()
}
