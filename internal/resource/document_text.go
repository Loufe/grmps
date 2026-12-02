package resource

import (
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// RenderText presents the native fields of a server record.
func (o Object) RenderText(p *output.Layout) {
	output.RenderServer(p, map[string]any(o))
}

// Objects is a server response holding an array of records.
type Objects []Object

// RenderText presents each record's native fields.
func (o Objects) RenderText(p *output.Layout) {
	items := make([]any, len(o))
	for i, record := range o {
		items[i] = map[string]any(record)
	}
	output.RenderServer(p, items)
}

// RenderText shows query results in the data layout, keeping each selected column.
func (r QueryResult) RenderText(p *output.Layout) { output.WriteData(p, r) }

func (r RecordRef) TextLabel() string {
	return strings.TrimSpace(r.Type + " " + r.GrampsID)
}

// FieldLabels names native field paths of r's record for text output, joined
// by commas (schema.Kind.FieldLabel).
func (r RecordRef) FieldLabels(paths ...string) string {
	labels := make([]string, len(paths))
	for i, path := range paths {
		labels[i] = schema.Kind{Singular: r.Type}.FieldLabel(path)
	}
	return strings.Join(labels, ", ")
}

func (r RecordRef) RenderText(p *output.Layout) {
	p.Line(r.TextLabel())
}

// Table shares the section layout, table and completeness line across
// listings; more continues a section that its command's result does not bound.
func (l Listing[T]) Table(p *output.Layout, label, more string, headers []string, row func(T) []string) {
	render := func(p *output.Layout) {
		rows := make([][]string, len(l.Records))
		for i, record := range l.Records {
			rows[i] = row(record)
		}
		p.Table(headers, rows)
		l.summary(p, more)
	}
	if label == "" {
		render(p)
	} else {
		p.Section(label, l.Count, render)
	}
}

// Completeness summarizes a listing its command bounds; the command says how
// to read more.
func (l Listing[T]) Completeness(p *output.Layout) { l.summary(p, "") }

func (l Listing[T]) summary(p *output.Layout, more string) {
	if !l.Complete {
		p.Line(output.Incomplete(l.Count, l.Total, more))
	}
}

// Documents lists records that each have a text view.
type Documents[T output.Text] struct{ Listing[T] }

func (l Documents[T]) RenderText(p *output.Layout) {
	recordSection(p, l.Listing, false)
	l.Completeness(p)
}

func recordSection[T output.Text](p *output.Layout, l Listing[T], detailed bool) {
	p.Section("Records", l.Count, func(p *output.Layout) {
		var records []map[string]any
		flush := func() {
			output.ServerTable(p, records)
			records = records[:0]
		}
		for _, record := range l.Records {
			if object, ok := any(record).(Object); ok && !detailed {
				records = append(records, map[string]any(object))
			} else {
				flush()
				p.Document(record)
			}
		}
		flush()
	})
}

// Page keeps the server's pagination visible beside the returned records.
type Page[T any] struct {
	Listing[T]
	Page     *int `json:"page"`
	PageSize int  `json:"page_size"`
	NextPage *int `json:"next_page"`
	Detailed bool `json:"-"`
}

// DocumentPage is a page of records that each have a text view.
type DocumentPage[T output.Text] struct{ Page[T] }

func (c DocumentPage[T]) RenderText(p *output.Layout) {
	recordSection(p, c.Listing, c.Detailed)
	c.Completeness(p)
}

func (c Page[T]) Completeness(p *output.Layout) {
	if c.Complete {
		return
	}
	summary := output.Incomplete(c.Count, c.Total, "")
	if c.Page != nil {
		summary = fmt.Sprintf("Page %d: %s", *c.Page, summary)
	}
	p.Line(summary)
}
