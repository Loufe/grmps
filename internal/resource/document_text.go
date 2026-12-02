package resource

import (
	"fmt"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/output"
)

// WriteText presents the native fields of a server record.
func (o Object) WriteText(w io.Writer) error {
	return output.WriteServer(w, map[string]any(o))
}

// Objects is a server response holding an array of records.
type Objects []Object

// WriteText presents each record's native fields.
func (o Objects) WriteText(w io.Writer) error {
	items := make([]any, len(o))
	for i, record := range o {
		items[i] = map[string]any(record)
	}
	return output.WriteServer(w, items)
}

// WriteText shows query results in the data layout, keeping each selected column.
func (r QueryResult) WriteText(w io.Writer) error { return output.WriteData(w, r) }

func (r RecordRef) TextLabel() string {
	return strings.TrimSpace(r.Type + " " + r.GrampsID)
}

func (r RecordRef) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.TextLabel())
	return p.Err()
}

// RenderText shares the section layout, table and completeness line across
// listings; more continues a section that its command's result does not bound.
func (l Listing[T]) RenderText(p *output.Layout, label, more string, headers []string, row func(T) []string) {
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

func (l Listing[T]) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if err := l.recordSection(p, false); err != nil {
		return err
	}
	l.Completeness(p)
	return p.Err()
}

func (l Listing[T]) recordSection(p *output.Layout, detailed bool) error {
	var err error
	p.Section("Records", l.Count, func(p *output.Layout) { err = l.renderRecords(p, detailed) })
	return err
}

func (l Listing[T]) renderRecords(p *output.Layout, detailed bool) error {
	var records []map[string]any
	flush := func() {
		output.ServerTable(p, records)
		records = records[:0]
	}
	for _, record := range l.Records {
		switch record := any(record).(type) {
		case Object:
			if detailed {
				p.Document(record)
			} else {
				records = append(records, map[string]any(record))
			}
		case output.Text:
			flush()
			p.Document(record)
		default:
			return fmt.Errorf("listing item %T has no text view", record)
		}
	}
	flush()
	return p.Err()
}

// Page keeps the server's pagination visible beside the returned records.
type Page[T any] struct {
	Listing[T]
	Page     *int `json:"page"`
	PageSize int  `json:"page_size"`
	NextPage *int `json:"next_page"`
	Detailed bool `json:"-"`
}

func (c Page[T]) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if err := c.recordSection(p, c.Detailed); err != nil {
		return err
	}
	c.Completeness(p)
	return p.Err()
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
