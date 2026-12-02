package output

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/Loufe/grmps/internal/dates"
)

// Text is a command document's terminal view.
type Text interface {
	RenderText(*Layout)
}

// Layout writes aligned fields and tables and remembers the first write error.
type Layout struct {
	writer io.Writer
	indent string
	err    error
}

func NewText(w io.Writer) *Layout { return &Layout{writer: w} }

func (p *Layout) Err() error { return p.err }

func (p *Layout) write(line string) {
	if p.err == nil {
		p.err = writeString(p.writer, line)
	}
}

func writeString(w io.Writer, value string) error {
	n, err := io.WriteString(w, value)
	if err == nil && n < len(value) {
		return io.ErrShortWrite
	}
	return err
}

// Line writes nonempty fragments on one line, escaping embedded controls.
func (p *Layout) Line(parts ...string) {
	var text strings.Builder
	for _, part := range parts {
		if part == "" {
			continue
		}
		if text.Len() > 0 {
			text.WriteByte(' ')
		}
		text.WriteString(Escape(part))
	}
	p.write(p.indent + text.String() + "\n")
}

func (p *Layout) Linef(format string, args ...any) { p.Line(fmt.Sprintf(format, args...)) }

// Block preserves paragraph breaks and indents each line.
func (p *Layout) Block(text string) {
	for line := range strings.Lines(text) {
		if strings.HasSuffix(line, "\n") {
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		}
		p.Line(line)
	}
}

func (p *Layout) Indent(render func(*Layout)) {
	indent := p.indent
	p.indent += "  "
	render(p)
	p.indent = indent
}

func (p *Layout) Section(label string, count int, render func(*Layout)) {
	p.Linef("%s (%d):", label, count)
	p.Indent(render)
}

// Document writes a typed view at the current indentation.
func (p *Layout) Document(document Text) {
	p.Raw(func(w io.Writer) error {
		nested := NewText(w)
		document.RenderText(nested)
		return nested.err
	})
}

// Raw lets a view write preformatted text at the current indentation and keeps
// the error write returns.
func (p *Layout) Raw(write func(io.Writer) error) {
	if p.err == nil {
		writer := p.writer
		if p.indent != "" {
			writer = &indentedWriter{writer: writer, indent: p.indent, atLineStart: true}
		}
		p.err = write(writer)
	}
}

// Fail keeps an error a view meets while rendering unless an earlier one failed it.
func (p *Layout) Fail(err error) {
	if p.err == nil {
		p.err = err
	}
}

type indentedWriter struct {
	writer      io.Writer
	indent      string
	atLineStart bool
}

func (w *indentedWriter) Write(data []byte) (int, error) {
	written := 0
	for len(data) > 0 {
		if w.atLineStart {
			if err := writeString(w.writer, w.indent); err != nil {
				return written, err
			}
			w.atLineStart = false
		}
		size := bytes.IndexByte(data, '\n') + 1
		if size == 0 {
			size = len(data)
		}
		n, err := w.writer.Write(data[:size])
		written += n
		if n > 0 {
			w.atLineStart = data[n-1] == '\n'
		}
		if err != nil {
			return written, err
		}
		if n < size {
			return written, io.ErrShortWrite
		}
		data = data[size:]
	}
	return written, nil
}

type Pair struct{ label, value string }

func Field(label string, value any) Pair {
	if value == nil {
		return Pair{}
	}
	return Pair{label, fmt.Sprint(value)}
}

// Fields skips empty values.
func (p *Layout) Fields(fields ...Pair) {
	rows := make([][]string, 0, len(fields))
	for _, field := range fields {
		if field.value != "" {
			rows = append(rows, []string{field.label + ":", field.value})
		}
	}
	p.aligned(rows, 1)
}

func (p *Layout) Table(headers []string, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	p.aligned(append([][]string{headers}, rows...), 2)
}

func (p *Layout) aligned(rows [][]string, padding int) {
	if p.err != nil || len(rows) == 0 {
		return
	}
	var buf strings.Builder
	table := tabwriter.NewWriter(&buf, 0, 4, padding, ' ', 0)
	for _, row := range rows {
		writeTableRow(table, p.indent, row)
	}
	_ = table.Flush() // The strings.Builder cannot fail.
	for line := range strings.Lines(buf.String()) {
		p.write(strings.TrimRight(line, " \n") + "\n")
	}
}

// writeTableRow keeps continuation lines in their original column.
func writeTableRow(table *tabwriter.Writer, indent string, row []string) {
	columns := make([][]string, len(row))
	lineCount := 1
	for i, cell := range row {
		cell = strings.ReplaceAll(cell, "\r\n", "\n")
		columns[i] = strings.Split(strings.TrimSuffix(cell, "\n"), "\n")
		lineCount = max(lineCount, len(columns[i]))
	}
	for line := range lineCount {
		_, _ = io.WriteString(table, indent)
		for i, column := range columns {
			if i > 0 {
				_, _ = io.WriteString(table, "\t")
			}
			if line < len(column) {
				_, _ = io.WriteString(table, Escape(column[line]))
			}
		}
		_, _ = io.WriteString(table, "\n")
	}
}

// Escape keeps terminal control characters out of a single field or cell.
func Escape(s string) string {
	if !strings.ContainsFunc(s, unicode.IsControl) {
		return s
	}
	var out strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			fmt.Fprintf(&out, "\\u%04x", r)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func Date(value map[string]any) string { return dates.DateText(value) }

// Join joins the non-empty parts with sep.
func Join(sep string, parts ...string) string {
	var present []string
	for _, part := range parts {
		if part != "" {
			present = append(present, part)
		}
	}
	return strings.Join(present, sep)
}

// More is how to read past the bounds that left a result incomplete: a larger
// value of each Raise flag, or each Use flag or value, such as --all.
type More struct{ Raise, Use []string }

// String is the one wording of a continuation hint, empty when there is no
// way to read more.
func (m More) String() string {
	ways := make([]string, 0, len(m.Raise)+len(m.Use))
	for _, flag := range m.Raise {
		ways = append(ways, "a larger "+flag)
	}
	ways = append(ways, m.Use...)
	if len(ways) == 0 {
		return ""
	}
	last := len(ways) - 1
	if last == 0 {
		return "Read more with " + ways[0] + "."
	}
	return "Read more with " + strings.Join(ways[:last], ", ") + " or " + ways[last] + "."
}

// Incomplete describes a bounded list and, for a section bounded apart from
// its command's result, the flag that continues it.
func Incomplete(count int, total *int, more string) string {
	n := fmt.Sprint(count)
	if total != nil && *total != count {
		n += fmt.Sprintf(" of %d", *total)
	}
	if count == 1 && (total == nil || *total == 1) {
		n += " record"
	} else {
		n += " records"
	}
	if total == nil {
		n += ", total unknown"
	}
	n += ", incomplete"
	if more != "" {
		n += "; " + more
	}
	return n
}
