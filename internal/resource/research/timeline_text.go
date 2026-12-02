package research

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (v PersonTimelineView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(resource.PersonLabel(v.Person))
	p.Fields(output.Field("Includes family events", v.IncludeFamilies))
	v.writeText(p, "Increase --limit or use --limit 0.")
	return p.Err()
}

func (v PlaceTimelineView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(v.Place.Str("gramps_id"), resource.PlaceName(v.Place))
	more := "Increase --limit or use --limit 0."
	if v.IncludeDescendants {
		p.Fields(output.Field("Places read", v.PlacesRead))
	}
	if !v.ScopeComplete {
		v.Total = nil // A partial place walk cannot report a total for the whole timeline.
		more = "Increase --max-places and, if needed, --limit."
	}
	v.writeText(p, more)
	return p.Err()
}

func (v Timeline) writeText(p *output.Layout, more string) {
	var matching string
	if v.Total != nil && *v.Total < v.ScopeTotal {
		matching = fmt.Sprintf("%d of %d", *v.Total, v.ScopeTotal)
	}
	p.Fields(output.Field("Dates", v.Dates), output.Field("Event categories", strings.Join(v.EventClasses, ", ")),
		output.Field("Event types", strings.Join(v.EventTypes, ", ")), output.Field("Matching events", matching))
	headers := append(slices.Clone(eventColumns), "Category")
	v.RenderText(p, "Events", more, headers, func(event TimelineEvent) []string {
		return append(eventTextRow(event.LinkedEvent), event.Category)
	})
	for _, event := range v.Records {
		id := event.Summary.Str("gramps_id")
		if len(event.Contexts) == 0 && !hasAnnotations(event.Annotations) {
			continue
		}
		p.Indent(func(p *output.Layout) {
			p.Linef("Event %s:", id)
			p.Indent(func(p *output.Layout) {
				rowsOf(p, "Context", event.Contexts, []string{"Record", "Title", "Role", "Primary vital"}, func(c TimelineContext) []string {
					return []string{c.TextLabel(), nativecode.TypeName(c.Title), nativecode.EventRole(c.Role), c.Primary}
				})
				writeAnnotations(p, event.Annotations)
			})
		})
	}
}
