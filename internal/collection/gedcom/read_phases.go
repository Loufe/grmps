package gedcom

import (
	"context"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
)

type syntaxDocument struct {
	lines        collection.Table
	roots, nodes []*node
}

// readSyntax retains the normalized lines and bounded syntax tree before
// interpreting a version, declaring records or following any references.
// GEDCOMLines keeps the normalized text as one run starting at line 1; node
// values share it rather than copying every line.
func readSyntax(ctx context.Context, text string) (syntaxDocument, error) {
	doc := syntaxDocument{lines: collection.GEDCOMLinesTable([]collection.Row{collection.GEDCOMLinesRow(1, text)}), roots: []*node{}, nodes: []*node{}}
	stack := []*node{}
	xrefs := map[string]bool{}
	previousLine := 0
	for i, rest, more := 0, text, true; more; i++ {
		var line string
		line, rest, more = strings.Cut(rest, "\n")
		if err := ctx.Err(); err != nil {
			return syntaxDocument{}, err
		}
		if line == "" {
			continue
		}
		n, err := parseLine(line, i+1)
		if err != nil {
			return syntaxDocument{}, err
		}
		level := n.Level
		if level > len(stack) {
			return syntaxDocument{}, fmt.Errorf("GEDCOM level jump on line %d", i+1)
		}
		for len(stack) > level {
			stack[len(stack)-1].endLine = previousLine
			stack = stack[:len(stack)-1]
		}
		if n.XRef != "" {
			if level != 0 {
				return syntaxDocument{}, fmt.Errorf("invalid GEDCOM xref on line %d", i+1)
			}
			if xrefs[n.XRef] {
				return syntaxDocument{}, fmt.Errorf("duplicate GEDCOM xref %s", n.XRef)
			}
			xrefs[n.XRef] = true
		}
		doc.nodes = append(doc.nodes, n)
		if level == 0 {
			doc.roots = append(doc.roots, n)
		} else {
			stack[level-1].Children = append(stack[level-1].Children, n)
		}
		stack = append(stack, n)
		previousLine = n.Line
	}
	for _, n := range stack {
		n.endLine = previousLine
	}
	markText(doc.nodes)

	return doc, nil
}

func (doc syntaxDocument) validateHeader(encoding string, text []byte) (int, error) {
	roots := doc.roots
	if err := validateBoundaries(roots); err != nil {
		return 0, err
	}
	version := roots[0].child("GEDC").value("VERS")
	if version != "5.5" && version != "5.5.1" && version != "5.5.5" && !strings.HasPrefix(version, "7.") {
		return 0, fmt.Errorf("unsupported GEDCOM version %q; use 5.5, 5.5.1, 5.5.5 or 7", version)
	}
	charset := roots[0].value("CHAR")
	if len(roots[0].children("CHAR")) > 1 {
		return 0, fmt.Errorf("GEDCOM HEAD has multiple CHAR declarations")
	}
	roots[0].used, roots[len(roots)-1].used = true, true
	roots[0].child("GEDC").used = true
	if form := roots[0].child("GEDC").child("FORM"); form != nil && form.Value == "LINEAGE-LINKED" {
		form.reference()
	}
	major := 5
	if strings.HasPrefix(version, "7.") {
		major = 7
	}
	if err := validateEncoding(charset, encoding, major, text); err != nil {
		return 0, err
	}
	return major, nil
}

func (doc syntaxDocument) validateNodes(ctx context.Context, b *collection.Builder, major int) error {
	nodes := doc.nodes
	for _, n := range nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		n.major = major
		if n.nonstandardSpacing {
			if major == 7 {
				return fmt.Errorf("invalid GEDCOM 7 structural spacing on line %d", n.Line)
			}
			b.Warn("nonstandard_spacing", "", "", fmt.Sprintf("GEDCOM extra structural spaces on line %d accepted for exporter tolerance", n.Line))
		}
		if n.XRef != "" && !isXRef(n.XRef, major) {
			return fmt.Errorf("invalid GEDCOM %d xref on line %d", major, n.Line)
		}
		if major == 7 && n.XRef == "@VOID@" {
			return fmt.Errorf("GEDCOM 7 reserves @VOID@ for null pointers, line %d", n.Line)
		}
		if major == 7 && strings.HasPrefix(n.Value, "@") && !strings.HasPrefix(n.Value, "@@") && !isXRef(n.Value, major) {
			return fmt.Errorf("invalid GEDCOM 7 pointer or unescaped text on line %d", n.Line)
		}
	}
	return nil
}

func (d *decoder) declareRoots(ctx context.Context, roots []*node) error {
	for _, n := range roots {
		if err := ctx.Err(); err != nil {
			return err
		}
		if n.XRef != "" {
			d.nodes[n.XRef] = n
		}
		d.declare(n)
		if d.b.Err() != nil {
			return d.b.Err()
		}
	}

	return nil
}

func (d *decoder) decodeRoots(ctx context.Context, roots []*node) error {
	for _, n := range roots {
		if err := ctx.Err(); err != nil {
			return err
		}
		d.decode(n)
		if d.b.Err() != nil {
			return d.b.Err()
		}
	}

	return nil
}

func (d *decoder) diagnoseRoots(roots []*node) {
	for _, n := range roots {
		d.diagnose(n, "", "")
	}
}

// markText records which nodes carry text, directly or in continuations, so
// unconverted values can be reported.
func markText(nodes []*node) {
	for i := len(nodes) - 1; i >= 0; i-- {
		n := nodes[i]
		n.hasText = n.Value != ""
		for _, child := range n.Children {
			if child.Tag == "CONT" || child.Tag == "CONC" && child.hasText {
				n.hasText = true
			}
		}
	}
}

func validateBoundaries(roots []*node) error {
	if len(roots) < 2 || roots[0].Tag != "HEAD" || roots[len(roots)-1].Tag != "TRLR" {
		return fmt.Errorf("GEDCOM needs HEAD and final TRLR")
	}
	for i, n := range roots {
		switch n.Tag {
		case "HEAD":
			if i != 0 || n.XRef != "" || n.Value != "" {
				return fmt.Errorf("invalid GEDCOM HEAD on line %d", n.Line)
			}
		case "TRLR":
			if i != len(roots)-1 || n.XRef != "" || n.Value != "" || len(n.Children) != 0 {
				return fmt.Errorf("invalid GEDCOM TRLR on line %d", n.Line)
			}
		}
	}
	return nil
}
