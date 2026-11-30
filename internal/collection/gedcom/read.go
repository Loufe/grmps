// Package gedcom reads GEDCOM 5.5, 5.5.1, 5.5.5 and 7 collections. Unknown structures
// remain in native subtrees and raw lines, with explicit conversion diagnostics.
package gedcom

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
)

type node struct {
	Level              int     `json:"level"`
	XRef               string  `json:"xref,omitempty"`
	Tag                string  `json:"tag"`
	Value              string  `json:"value"`
	Line               int     `json:"line"`
	Children           []*node `json:"children,omitempty"`
	major              int
	endLine            int
	hasText            bool
	privacyRead        bool
	privacyValue       bool
	used               bool
	valueUsed          bool
	owner              string
	nonstandardSpacing bool
}

func (n *node) children(tag string) []*node {
	out := []*node{}
	for _, child := range n.Children {
		if child.Tag == tag {
			out = append(out, child)
		}
	}
	return out
}
func (n *node) child(tag string) *node {
	if n == nil {
		return nil
	}
	for _, child := range n.Children {
		if child.Tag == tag {
			return child
		}
	}
	return nil
}
func (n *node) text() string {
	var out strings.Builder
	n.writeText(&out)
	return out.String()
}
func (n *node) writeText(out *strings.Builder) {
	if n == nil {
		return
	}
	n.used, n.valueUsed = true, true
	text := n.Value
	switch n.major {
	case 7:
		text = unescapeLeadingAt(text)
	case 5:
		text = strings.ReplaceAll(text, "@@", "@")
	}
	out.WriteString(text)
	for _, child := range n.Children {
		switch child.Tag {
		case "CONT":
			out.WriteByte('\n')
			child.writeText(out)
		case "CONC":
			child.writeText(out)
		}
	}
}
func (n *node) value(tag string) string { return n.child(tag).text() }
func (n *node) reference() string {
	n.used, n.valueUsed = true, true
	return n.Value
}
func (n *node) pointer() bool {
	if isXRef(n.Value, n.major) && (n.major == 5 || n.Value != "@VOID@") {
		n.reference()
		return true
	}
	return false
}
func (n *node) voidPointer() bool { return n.major == 7 && n.Value == "@VOID@" }

// Input is limited to 64 MiB. Decoded output is linear in the input lines,
// apart from links between multi-file media and their sharers, so fixed record
// and link counts comfortably above dense 64 MiB files bound a read's memory.
var defaultLimits = limits{input: 64 << 20, decoded: collection.Limits{Records: 1 << 22, Links: 1 << 23}}

type limits struct {
	input   int64
	decoded collection.Limits
}

func Read(ctx context.Context, path string, o collection.ReadOptions) (*collection.Snapshot, error) {
	return read(ctx, path, o, defaultLimits)
}

// read lets tests select smaller caps.
func read(ctx context.Context, path string, o collection.ReadOptions, caps limits) (*collection.Snapshot, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	body, err := fileinput.Read(ctx, path, caps.input)
	if err != nil {
		return nil, err
	}
	hash, size := fmt.Sprintf("%x", sha256.Sum256(body)), int64(len(body))
	decoded, encoding, err := decodeInput(body)
	if err != nil {
		return nil, err
	}
	text := normalizeLines(decoded)
	s := collection.NewSnapshot(collection.Origin{Format: "gedcom", Path: path, SHA256: hash, Bytes: size})
	doc, err := readSyntax(ctx, text)
	if err != nil {
		return nil, err
	}
	major, err := doc.validateHeader(encoding, decoded)
	if err != nil {
		return nil, err
	}
	b := collection.NewBuilder(s, caps.decoded)
	if err := doc.validateNodes(ctx, b, major); err != nil {
		return nil, err
	}
	s.Tables = append(s.Tables, doc.lines)
	graph := decoder{b: b, refs: map[string][]string{}, declared: map[*node][]string{}, nodes: map[string]*node{}}
	if err := graph.declareRoots(ctx, doc.roots); err != nil {
		return nil, err
	}
	if err := graph.decodeRoots(ctx, doc.roots); err != nil {
		return nil, err
	}
	graph.diagnoseRoots(doc.roots)
	if _, err := b.Snapshot(); err != nil {
		return nil, err
	}
	if err := s.Finish(ctx, o, "GEDCOM changed during reading"); err != nil {
		return nil, err
	}
	return s, nil
}

// normalizeLines converts CRLF and CR line endings to LF in one copy.
func normalizeLines(text []byte) string {
	var out strings.Builder
	out.Grow(len(text))
	for {
		i := bytes.IndexByte(text, '\r')
		if i < 0 {
			out.Write(text)
			return out.String()
		}
		out.Write(text[:i])
		out.WriteByte('\n')
		text = text[i+1:]
		if len(text) > 0 && text[0] == '\n' {
			text = text[1:]
		}
	}
}
