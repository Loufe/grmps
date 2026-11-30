package gazetteer

import (
	"io"

	"github.com/Loufe/grmps/internal/output"
)

func (f Feature) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(f.ID, f.Name)
	p.Fields(output.Field("Type", f.FeatureType), output.Field("Status", f.statusText()),
		output.Field("Province", f.Jurisdiction.ProvinceName), output.Field("Location", f.Jurisdiction.Location),
		output.Field("Latitude", f.Latitude), output.Field("Longitude", f.Longitude),
		output.Field("Decision date", f.DecisionDate), output.Field("URL", f.URL))
	return p.Err()
}

func (r SearchResult) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("CGNDB name search", r.Query))
	p.Section("Candidates", len(r.Candidates), func(p *output.Layout) {
		rows := make([][]string, 0, len(r.Candidates))
		for _, f := range r.Candidates {
			rows = append(rows, []string{f.ID, f.Name, f.FeatureType, f.Jurisdiction.Province, f.statusText(), f.Latitude.String(), f.Longitude.String()})
		}
		p.Table([]string{"ID", "Name", "Type", "Province", "Status", "Latitude", "Longitude"}, rows)
	})
	if !r.Complete {
		p.Line("More candidates may exist. Increase --limit or narrow the name search.")
	}
	return p.Err()
}

func (f Feature) statusText() string {
	if f.Historical {
		return "previously official"
	}
	return f.Status
}
