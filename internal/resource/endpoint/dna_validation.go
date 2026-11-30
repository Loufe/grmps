package endpoint

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

// Native DNA storage: a directional person association with its segment
// table in a note, and the first Y-DNA person attribute.
const (
	DNARelation   = "DNA"
	DNANoteType   = "Association Note"
	YDNAAttribute = "Y-DNA"
)

// DNARejection explains an input row (segment line or SNP list item) that
// native parsing fails on, misreads or ignores.
type DNARejection struct {
	Row    int    `json:"row"`
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

func rejectionError(what string, rejected []DNARejection, accepted int) error {
	if len(rejected) == 0 && accepted > 0 {
		return nil
	}
	if len(rejected) == 0 {
		return fault.InvalidInput(fmt.Errorf("no %s were supplied", what))
	}
	lines := []string{}
	for _, row := range rejected {
		lines = append(lines, fmt.Sprintf("%d (%q): %s", row.Row, row.Text, row.Reason))
	}
	return fault.InvalidInput(fmt.Errorf("%d %s rejected: %s", len(rejected), what, strings.Join(lines, "; ")))
}

// DNAStructure is how the native parser splits a segment table: the delimiter
// of its first row and, when that row is a header, its columns. Failing rows
// have four or more fields but too few for the header's chromosome, start,
// end and centimorgan columns; the parser's IndexError is not caught
// (gramps-web-api 3.26.1 api/dna.py:263-266,274-296), so parsing the table
// fails with a server error, as does every DNA match read of a person whose
// association holds the note directly or through a citation. Shifted rows have
// more fields than the header, usually from a delimiter inside a value, so
// later values are read from the wrong columns.
type DNAStructure struct {
	Delimiter string         `json:"delimiter,omitempty"`
	Header    []string       `json:"header,omitempty"`
	Rows      int            `json:"rows"` // Non-blank data rows.
	Failing   []DNARejection `json:"failing"`
	Shifted   []DNARejection `json:"shifted"`
}

// Err refuses a table with rows the server fails on.
func (s DNAStructure) Err() error {
	if len(s.Failing) == 0 {
		return nil
	}
	return rejectionError("DNA segment rows", s.Failing, 0)
}

var dnaNumeric = regexp.MustCompile(`^\d[\d.,]*$`)

// CheckDNAStructure splits text as the native parser does (api/dna.py:91-101,
// 240-253) and reports failing and shifted rows.
func CheckDNAStructure(text string) DNAStructure {
	s := DNAStructure{Failing: []DNARejection{}, Shifted: []DNARejection{}}
	leading := text[:len(text)-len(strings.TrimLeftFunc(text, unicode.IsSpace))]
	first := strings.Count(leading, "\n") + 1
	rows := strings.Split(strings.TrimSpace(text), "\n")
	for _, delimiter := range []string{"\t", ",", ";"} {
		if strings.Count(rows[0], delimiter) >= 3 {
			s.Delimiter = delimiter
			break
		}
	}
	if s.Delimiter == "" {
		return s
	}
	data, last := 0, -1
	if header := strings.Split(rows[0], s.Delimiter); len(rows) >= 2 && utf8.RuneCountInString(rows[0]) >= 4 && !slices.ContainsFunc(header, dnaNumericColumn) {
		s.Header, data, last = header, 1, dnaLastRequiredColumn(header)
	}
	for i := data; i < len(rows); i++ {
		if strings.TrimSpace(rows[i]) == "" {
			continue
		}
		s.Rows++
		row := DNARejection{Row: first + i, Text: rows[i]}
		switch fields := strings.Count(rows[i], s.Delimiter) + 1; {
		case last < 0: // Headerless default columns, or a header the parser reads no rows with.
		case fields >= 4 && fields <= last:
			row.Reason = fmt.Sprintf("row has %d fields; the header's chromosome, start, end and centimorgan columns need %d, and Gramps Web fails on shorter rows", fields, last+1)
			s.Failing = append(s.Failing, row)
		case fields > len(s.Header):
			row.Reason = fmt.Sprintf("row has %d fields; the header has %d", fields, len(s.Header))
			s.Shifted = append(s.Shifted, row)
		}
	}
	return s
}

// dnaNumericColumn mirrors the native header test: a header has no number-like column.
func dnaNumericColumn(value string) bool {
	if value == "" {
		return false
	}
	if _, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
		return true
	}
	return dnaNumeric.MatchString(value)
}

// dnaLastRequiredColumn matches the chromosome, start, end and centimorgan
// columns as the native parser does (api/dna.py:169-198) and returns the last
// of them, or -1 when one is missing and the parser reads no rows.
func dnaLastRequiredColumn(header []string) int {
	used := []int{}
	for _, match := range []func(string) bool{
		func(c string) bool { return strings.HasPrefix(c, "chr") },
		func(c string) bool { return strings.Contains(c, "start") },
		func(c string) bool {
			return strings.Contains(c, "end") || strings.Contains(c, "stop") || strings.Contains(c, "length") && !strings.Contains(c, "morgan")
		},
		func(c string) bool {
			return strings.HasPrefix(c, "cm") || strings.Contains(c, "centimorgan") || strings.Contains(c, "length")
		},
	} {
		column := -1
		for i, name := range header {
			if !slices.Contains(used, i) && match(strings.ToLower(strings.TrimSpace(name))) {
				column = i
				break
			}
		}
		if column < 0 {
			return -1
		}
		used = append(used, column)
	}
	return slices.Max(used)
}

// DNAAnalysis compares a segment table with its native parse, which skips
// rows it cannot read and reads a number it cannot cast as 0 (api/dna.py:60-88,
// 259-268). A number read with the wrong separator, such as a position of
// 12.5 read as 125 or 1,234 centimorgans read as 1.234, cannot be detected.
type DNAAnalysis struct {
	DNAStructure
	Segments int       `json:"segments"`
	Skipped  int       `json:"skipped"` // Non-blank data rows without a segment.
	Zero     []DNAZero `json:"zero_values"`
}

func (a DNAAnalysis) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Rows", a.Rows), output.Field("Segments parsed", a.Segments), output.Field("Rows skipped", a.Skipped))
	renderDNARejections(p, "Rows with excess columns", a.Shifted)
	if len(a.Zero) > 0 {
		p.Section("Segments with zero values", len(a.Zero), func(p *output.Layout) {
			for _, zero := range a.Zero {
				p.Linef("Segment %d, chromosome %s: %s", zero.Segment, zero.Chromosome, strings.Join(zero.Fields, ", "))
			}
		})
	}
	return p.Err()
}

func renderDNARejections(p *output.Layout, label string, rows []DNARejection) {
	if len(rows) > 0 {
		p.Section(label, len(rows), func(p *output.Layout) {
			for _, row := range rows {
				p.Linef("%d: %s", row.Row, row.Reason)
			}
		})
	}
}

// DNAZero is a native segment whose start, end or centimorgans read as 0.
type DNAZero struct {
	Segment    int      `json:"segment"`
	Chromosome string   `json:"chromosome"`
	Fields     []string `json:"fields"`
}

// AnalyzeDNA reports the rows native parsing skipped and the values it read as 0.
func AnalyzeDNA(structure DNAStructure, native []resource.Object) DNAAnalysis {
	a := DNAAnalysis{DNAStructure: structure, Segments: len(native), Skipped: max(structure.Rows-len(native), 0), Zero: []DNAZero{}}
	for i, segment := range native {
		zero := DNAZero{Segment: i + 1, Chromosome: segment.Str("chromosome"), Fields: []string{}}
		for _, field := range []string{"start", "stop", "cM"} {
			if value, err := strconv.ParseFloat(segment.Str(field), 64); err == nil && value == 0 {
				zero.Fields = append(zero.Fields, field)
			}
		}
		if len(zero.Fields) > 0 {
			a.Zero = append(a.Zero, zero)
		}
	}
	return a
}

// Err reports every finding, for a strict check.
func (a DNAAnalysis) Err() error {
	findings := []string{}
	if a.Segments == 0 {
		findings = append(findings, "the native parser reads no segments")
	}
	if a.Skipped > 0 {
		findings = append(findings, fmt.Sprintf("the native parser skips %d of %d rows", a.Skipped, a.Rows))
	}
	if len(a.Shifted) > 0 {
		findings = append(findings, fmt.Sprintf("%d rows have more fields than the header", len(a.Shifted)))
	}
	if len(a.Zero) > 0 {
		findings = append(findings, fmt.Sprintf("%d segments have a start, end or centimorgans of 0", len(a.Zero)))
	}
	if len(findings) == 0 {
		return nil
	}
	return fault.InvalidInput(errors.New(strings.Join(findings, "; ")))
}

// YDNASNP is one validated SNP test result.
type YDNASNP struct {
	SNP    string `json:"snp"`
	Result string `json:"result"`
}

type YDNAValidation struct {
	Value    string         `json:"value"`
	SNPs     []YDNASNP      `json:"snps"`
	Rejected []DNARejection `json:"rejected"`
}

func (v YDNAValidation) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Section("SNP results", len(v.SNPs), func(p *output.Layout) {
		for _, snp := range v.SNPs {
			p.Line(snp.SNP + snp.Result)
		}
	})
	renderDNARejections(p, "Rejected SNPs", v.Rejected)
	return p.Err()
}

func (v YDNAValidation) Err() error {
	return rejectionError("Y-DNA SNP items", v.Rejected, len(v.SNPs))
}

var ydnaItem = regexp.MustCompile(`^([^\s+,]*[^\s+,-])([+-])$`)

// ValidateYDNA checks the comma-separated SNP+/SNP- list yclade reads, which
// silently ignores malformed items and SNPs reported both positive and negative.
// Value is the trimmed text to store.
func ValidateYDNA(text string) YDNAValidation {
	v := YDNAValidation{Value: strings.TrimSpace(text), SNPs: []YDNASNP{}, Rejected: []DNARejection{}}
	if v.Value == "" {
		return v
	}
	seen := map[string]int{}
	for i, item := range strings.Split(v.Value, ",") {
		item = strings.TrimSpace(item)
		match := ydnaItem.FindStringSubmatch(item)
		reason := ""
		if match == nil {
			reason = "item must be an SNP name followed by + or -, without spaces"
		} else if previous, found := seen[match[1]]; found {
			reason = fmt.Sprintf("SNP %s repeats item %d", match[1], previous)
		}
		if reason != "" {
			v.Rejected = append(v.Rejected, DNARejection{Row: i + 1, Text: item, Reason: reason})
			continue
		}
		seen[match[1]] = i + 1
		v.SNPs = append(v.SNPs, YDNASNP{SNP: match[1], Result: match[2]})
	}
	return v
}
