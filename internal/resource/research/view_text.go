package research

import (
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (v NoteView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(nativecode.TypeName(v.GrampsID), nativecode.TypeName(v.Type))
	p.Fields(output.Field("Private", privateLabel(v.Private)))
	p.Block(v.Text)
	return p.Err()
}

func (v TagView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(nativecode.TypeName(v.Name))
	p.Fields(output.Field("Color", nativecode.TypeName(v.Color)), output.Field("Priority", v.Priority))
	return p.Err()
}

func privateLabel(value any) string {
	if value == true {
		return "yes"
	}
	return ""
}

func joined(sep string, parts ...string) string {
	var text strings.Builder
	for _, part := range parts {
		if part == "" {
			continue
		}
		if text.Len() > 0 {
			text.WriteString(sep)
		}
		text.WriteString(part)
	}
	return text.String()
}

func rowsOf[T any](p *output.Layout, label string, items []T, cols []string, row func(T) []string) {
	list := resource.CompleteListing(items)
	list.RenderText(p, label, "", cols, row)
}

func writeOriginalURLs(p *output.Layout, values []string) {
	if len(values) > 0 {
		p.Lines("Original URLs", values)
	}
}

func originalURLs(summary resource.Object) []string {
	if value := summary.Str("original_url"); value != "" {
		return []string{value}
	}
	values, _ := summary["original_urls"].([]string)
	return values
}

func placeLabel(value any) string {
	switch value := value.(type) {
	case PlaceLabel:
		return joined(" ", nativecode.TypeName(value.GrampsID), value.Name)
	case resource.Object:
		return resource.PersonLabel(value)
	default:
		return nativecode.TypeName(value)
	}
}

func eventTextRow(event *LinkedEvent) []string {
	if event == nil {
		return make([]string, 5)
	}
	s := event.Summary
	return []string{s.Str("gramps_id"), s.Str("type"), s.Str("date"), placeLabel(s["place"]), s.Str("description")}
}

var eventColumns = []string{"ID", "Event", "Date", "Place", "Description"}

func recordTitle(record resource.Object, kind string) string {
	switch kind {
	case "event":
		kind, description := record.Str("type"), record.Str("description")
		if description == kind {
			return kind
		}
		return joined(" ", kind, description)
	case "family":
		return joined(" ", record.Str("relationship"), record.Str("marriage"))
	case "citation":
		return record.Str("page")
	case "media":
		return record.Str("desc")
	case "note":
		return record.Str("text")
	}
	return joined(" ", record.Str("name"), record.Str("title"))
}
