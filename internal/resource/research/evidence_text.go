package research

import (
	"io"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (v RepositoryView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(nativecode.TypeName(v.GrampsID), nativecode.TypeName(v.Name))
	p.Fields(output.Field("Type", nativecode.TypeName(v.Type)))
	repositoryURLs(p, resource.List(v.URLs))
	locationRows(p, "Addresses", resource.List(v.Addresses))
	return p.Err()
}

func locationRows(p *output.Layout, label string, records []resource.Object) {
	rowsOf(p, label, records, []string{"Location", "Phone", "Date"}, func(record resource.Object) []string {
		return []string{resource.AddressLabel(record), record.Str("phone"), output.Date(record.Obj("date"))}
	})
}

func repositoryURLs(p *output.Layout, links []resource.Object) {
	if len(links) > 0 {
		rowsOf(p, "URLs", links, []string{"URL", "Description", "Type"}, func(link resource.Object) []string {
			return []string{link.Str("path"), link.Str("desc"), nativecode.TypeName(link["type"])}
		})
	}
}

func (v SourceView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Block(output.Join(" ", nativecode.TypeName(v.GrampsID), nativecode.TypeName(v.Title)))
	p.Fields(output.Field("Author", v.Author), output.Field("Publication", v.Publication), output.Field("Abbreviation", v.Abbreviation))
	if len(v.Repositories) > 0 {
		repositoryLocations(p, v.Repositories)
	}
	writeOriginalURLs(p, originalURLs(v.URLs))
	return p.Err()
}

func repositoryLocations(p *output.Layout, locations []RepositoryLocation) {
	rowsOf(p, "Repositories", locations, []string{"ID", "Repository", "Call number", "Medium"}, func(location RepositoryLocation) []string {
		repo := location.Repository
		return []string{nativecode.TypeName(repo.GrampsID), nativecode.TypeName(repo.Name), nativecode.TypeName(location.CallNumber), nativecode.TypeName(location.Medium)}
	})
}

func writeAnnotations(p *output.Layout, v Annotations) {
	if len(v.Evidence) > 0 {
		evidenceText(p, resource.CompleteListing(v.Evidence), "Evidence")
	}
	if len(v.Notes) > 0 {
		resource.NoteExcerpts(p, resource.CompleteListing(v.Notes), "")
	}
}

func hasAnnotations(v Annotations) bool {
	return len(v.Evidence) > 0 || len(v.Notes) > 0
}

func evidenceText(p *output.Layout, listing resource.Listing[resource.Object], label string) {
	listing.RenderText(p, label, "Use --evidence citations or higher, or increase --linked-limit.", []string{"ID", "Page", "Date", "Confidence", "Source"}, citationRow)
	for _, citation := range listing.Records {
		citationLocations(p, citation)
	}
}

func citationLocations(p *output.Layout, citation resource.Object) {
	links := originalURLs(citation)
	source, _ := citation["source"].(*SourceView)
	hasSourceLocation := source != nil && (len(source.Repositories) > 0 || len(source.URLs) > 0)
	if len(links) == 0 && !hasSourceLocation {
		return
	}
	p.Indent(func(p *output.Layout) {
		p.Linef("Citation %s:", citation.Str("gramps_id"))
		p.Indent(func(p *output.Layout) {
			writeOriginalURLs(p, links)
			if source != nil {
				if len(source.Repositories) > 0 {
					repositoryLocations(p, source.Repositories)
				}
				if urls := originalURLs(source.URLs); len(urls) > 0 {
					p.Lines("Source original URLs", urls)
				}
			}
		})
	})
}

func citationRow(citation resource.Object) []string {
	sourceName := citation.Str("source")
	if source, ok := citation["source"].(*SourceView); ok && source != nil {
		sourceName = output.Join(" ", nativecode.TypeName(source.GrampsID), nativecode.TypeName(source.Title), nativecode.TypeName(source.Publication))
	}
	return []string{citation.Str("gramps_id"), citation.Str("page"), citation.Str("date"), citation.Str("confidence"), sourceName}
}
