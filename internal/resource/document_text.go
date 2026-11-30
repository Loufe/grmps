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

func (r RecordRef) TextLabel() string {
	return strings.TrimSpace(r.Type + " " + r.GrampsID)
}

func (r RecordRef) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.TextLabel())
	return p.Err()
}

// RenderText shares the section layout, table and completeness line across listings.
func (l Listing[T]) RenderText(p *output.Layout, label, more string, headers []string, row func(T) []string) {
	render := func(p *output.Layout) {
		rows := make([][]string, len(l.Records))
		for i, record := range l.Records {
			rows[i] = row(record)
		}
		p.Table(headers, rows)
		l.Completeness(p, more)
	}
	if label == "" {
		render(p)
	} else {
		p.Section(label, l.Count, render)
	}
}

func (l Listing[T]) Completeness(p *output.Layout, more string) {
	if !l.Complete {
		p.Line(output.Incomplete(l.Count, l.Total, more))
	}
}

func (l Listing[T]) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if err := l.recordSection(p, false); err != nil {
		return err
	}
	l.Completeness(p, "increase or remove --limit")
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
	c.Completeness(p, "use --all or increase --limit")
	return p.Err()
}

func (c Page[T]) Completeness(p *output.Layout, more string) {
	if c.Complete {
		return
	}
	if c.NextPage != nil {
		more = fmt.Sprintf("next page %d (--page %d)", *c.NextPage, *c.NextPage)
	}
	summary := output.Incomplete(c.Count, c.Total, more)
	if c.Page != nil {
		summary = fmt.Sprintf("Page %d: %s", *c.Page, summary)
	}
	p.Line(summary)
}
