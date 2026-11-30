package resource

import (
	"cmp"
	"fmt"
	"io"

	"github.com/Loufe/grmps/internal/output"
)

func (m MediaDownload) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(m.GrampsID)
	p.Fields(output.Field("Variant", m.Variant), output.Field("Content type", m.MIME), output.Field("Bytes", m.Bytes))
	if len(m.Region) > 0 {
		p.Fields(output.Field("Region", m.Region))
	}
	if m.Size > 0 {
		p.Fields(output.Field("Requested size", m.Size))
	}
	if m.MediaSource != nil {
		p.Fields(output.Field("Source content type", m.MediaSource.MIME), output.Field("Source bytes", m.MediaSource.Bytes))
	}
	if m.MediaTile != nil {
		p.Linef("Tile: zoom %d, x %d, y %d", m.Z, m.X, m.Y)
	}
	return p.Err()
}

func (r FileVerification) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Verified", r.Verified), output.Field("Bytes", r.Bytes), output.Field("SHA256", r.SHA256))
	return p.Err()
}

func (r MissingMediaReport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Unique paths", r.UniquePaths))
	p.Section("Missing originals", r.Count, func(p *output.Layout) {
		for _, record := range r.Records {
			p.Line(record.Str("gramps_id"), cmp.Or(record.Str("description"), record.Str("desc")), record.Str("path"), output.ServerLabel(record.Str("issue")))
			if owners, ok := record["owners"].([]MissingMediaOwner); ok && len(owners) > 0 {
				p.Indent(func(p *output.Layout) {
					p.Section("Owners", len(owners), func(p *output.Layout) {
						for _, owner := range owners {
							p.Line(owner.TextLabel(), cmp.Or(owner.Summary.Str("name"), owner.Summary.Str("title"), owner.displayName), fmt.Sprintf("(%d references)", len(owner.Locations)))
						}
					})
				})
			}
		}
		r.Completeness(p, "increase or remove --limit")
	})
	return p.Err()
}
