package collection

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
)

// GEDCOMRange locates a native subtree in the shared GEDCOMLines table. Line
// numbers are physical, one-based and inclusive, including any blank lines.
type GEDCOMRange struct {
	FirstLine int `json:"first_line"`
	LastLine  int `json:"last_line"`
}

// GEDCOMSource returns the line range of a record's native subtree, both
// before and after the raw row has been serialized into a bundle. A GEDCOM
// place has none: the events naming it keep its lines.
func GEDCOMSource(row Row) (GEDCOMRange, bool) {
	var span GEDCOMRange
	if jsoninput.Decode([]byte(row.String("GEDCOM")), &span) != nil || span.FirstLine <= 0 || span.LastLine < span.FirstLine {
		return GEDCOMRange{}, false
	}
	return span, true
}

// GEDCOMLines stores physical lines compactly: each row is a run of
// consecutive lines joined by LF, starting at line FirstLine. A reader keeps
// one run for the whole normalized input, and a bundle one per selected range.
const (
	GEDCOMLinesName = "GEDCOMLines"
	gedcomFirstLine = "FirstLine"
	gedcomText      = "Text"
)

func GEDCOMLinesTable(rows []Row) Table {
	return Table{Name: GEDCOMLinesName, Columns: []string{gedcomFirstLine, gedcomText}, Rows: rows}
}

func GEDCOMLinesRow(firstLine int, text string) Row {
	return Row{gedcomFirstLine: int64(firstLine), gedcomText: text}
}

// gedcomCursor reads ascending, non-overlapping line ranges from the runs of
// a GEDCOMLines table in one pass. offset locates line in the current run;
// row equals len(rows) once every run is consumed.
type gedcomCursor struct {
	rows              []Row
	row, line, offset int
}

func newGEDCOMCursor(rows []Row) *gedcomCursor {
	c := &gedcomCursor{rows: rows, row: -1}
	c.nextRun()
	return c
}

func (c *gedcomCursor) nextRun() {
	c.row++
	if c.row < len(c.rows) {
		c.line, c.offset = int(c.rows[c.row].Integer(gedcomFirstLine)), 0
	}
}

// end returns the offset just past the current line's text.
func (c *gedcomCursor) end() int {
	run := c.rows[c.row].String(gedcomText)
	if i := strings.IndexByte(run[c.offset:], '\n'); i >= 0 {
		return c.offset + i
	}
	return len(run)
}

// step moves to the following physical line.
func (c *gedcomCursor) step() {
	if end := c.end(); end < len(c.rows[c.row].String(gedcomText)) {
		c.offset, c.line = end+1, c.line+1
	} else {
		c.nextRun()
	}
}

// text returns lines first through last, or false when a line is absent. A
// range within one run shares its text.
func (c *gedcomCursor) text(first, last int) (string, bool) {
	for c.row < len(c.rows) && c.line < first {
		c.step()
	}
	var parts []string
	row, start, end := c.row, c.offset, c.offset
	for line := first; line <= last; line++ {
		if c.row >= len(c.rows) || c.line != line {
			return "", false
		}
		if c.row != row {
			parts = append(parts, c.rows[row].String(gedcomText)[start:end])
			row, start = c.row, c.offset
		}
		end = c.end()
		c.step()
	}
	if row >= len(c.rows) {
		return "", false
	}
	return strings.Join(append(parts, c.rows[row].String(gedcomText)[start:end]), "\n"), true
}

// GEDCOMText returns the native lines of a range from a snapshot or bundle.
func GEDCOMText(tables []Table, span GEDCOMRange) (string, bool) {
	for _, table := range tables {
		if table.Name == GEDCOMLinesName && len(table.Rows) != 0 {
			return newGEDCOMCursor(table.Rows).text(span.FirstLine, span.LastLine)
		}
	}
	return "", false
}

// Retain each selected native line once, including overlapping subtrees, so a
// bundle remains self-contained without copying every owner's descendants.
func (s *Snapshot) selectedGEDCOMTables(records []Record, boundaries []Boundary) []Table {
	if s.Origin.Format != "gedcom" {
		return nil
	}
	var ranges []GEDCOMRange
	add := func(row Row) {
		if span, ok := GEDCOMSource(row); ok {
			ranges = append(ranges, span)
		}
	}
	for _, record := range records {
		add(record.Raw)
	}
	for _, boundary := range boundaries {
		add(boundary.Person.Raw)
	}
	if len(ranges) == 0 {
		return nil
	}
	slices.SortFunc(ranges, func(a, b GEDCOMRange) int { return cmp.Compare(a.FirstLine, b.FirstLine) })
	merged := ranges[:0]
	for _, span := range ranges {
		if len(merged) == 0 || span.FirstLine > merged[len(merged)-1].LastLine {
			merged = append(merged, span)
		} else {
			merged[len(merged)-1].LastLine = max(merged[len(merged)-1].LastLine, span.LastLine)
		}
	}
	for _, table := range s.Tables {
		if table.Name != GEDCOMLinesName || len(table.Rows) == 0 {
			continue
		}
		rows := []Row{}
		cursor := newGEDCOMCursor(table.Rows)
		for _, span := range merged {
			if text, ok := cursor.text(span.FirstLine, span.LastLine); ok {
				rows = append(rows, GEDCOMLinesRow(span.FirstLine, text))
			}
		}
		return []Table{GEDCOMLinesTable(rows)}
	}
	return nil
}
