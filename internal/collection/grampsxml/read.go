// Package grampsxml reads Gramps XML (.gramps, gzip or plain XML) collections.
// Every primary object keeps its complete native element, and references keep
// their native attributes and nested evidence, so data the shared import model
// does not convert stays in the bundle with an explicit diagnostic.
package grampsxml

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
)

// The file is untrusted: decompressed XML, single element text, nesting, the
// elements of one object and the kinds of skipped object are bounded, and objects are decoded one at a
// time from the token stream rather than as one document tree. Each element
// yields at most one record and two links, so decoded output is linear in the
// input; record and link counts, checked after each object, cap degenerate
// dense files whose small elements cost far more memory than their bytes.
const (
	maxXMLBytes       = 128 << 20
	maxTextBytes      = 8 << 20
	maxDepth          = 32
	maxObjectElements = 1 << 16
	maxSkippedKinds   = 1 << 10
)

type limits struct {
	text    int64
	decoded collection.Limits
}

var defaultLimits = limits{text: maxTextBytes, decoded: collection.Limits{Records: 1 << 20, Links: 1 << 21}}

const namespace = "http://gramps-project.org/xml/"

type node struct {
	Tag      string            `json:"tag"`
	Attrs    map[string]string `json:"attrs,omitempty"`
	Text     string            `json:"text,omitempty"`
	Children []*node           `json:"children,omitempty"`
}

func (n *node) attr(key string) string {
	if n == nil {
		return ""
	}
	return n.Attrs[key]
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
func (n *node) children(tag string) []*node {
	out := []*node{}
	for _, child := range n.Children {
		if child.Tag == tag {
			out = append(out, child)
		}
	}
	return out
}
func (n *node) text(tag string) string {
	if child := n.child(tag); child != nil {
		return child.Text
	}
	return ""
}

// element writes a node's tag and attributes in XML form for evidence text.
func (n *node) element() string {
	var out strings.Builder
	out.WriteString("<" + n.Tag)
	keys := make([]string, 0, len(n.Attrs))
	for key := range n.Attrs {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		out.WriteString(" " + key + "=\"")
		_ = xml.EscapeText(&out, []byte(n.Attrs[key]))
		out.WriteString("\"")
	}
	out.WriteString("/>")
	return out.String()
}

type limitedReader struct {
	r io.Reader
	n int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, fmt.Errorf("gramps XML exceeds %d decompressed bytes", int64(maxXMLBytes))
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

// tokenLimiter bounds the input of one token: encoding/xml buffers a complete
// text run, tag or comment before returning it.
type tokenLimiter struct {
	r               *bufio.Reader
	n, start, limit int64
}

func (l *tokenLimiter) ReadByte() (byte, error) {
	if l.n-l.start >= l.limit {
		return 0, fmt.Errorf("gramps XML token exceeds %d bytes", l.limit)
	}
	b, err := l.r.ReadByte()
	if err == nil {
		l.n++
	}
	return b, err
}

func (l *tokenLimiter) Read(p []byte) (int, error) {
	for i := range p {
		b, err := l.ReadByte()
		if err != nil {
			return i, err
		}
		p[i] = b
	}
	return len(p), nil
}

type tokens struct {
	*xml.Decoder
	input *tokenLimiter
}

func (t tokens) Token() (xml.Token, error) {
	token, err := t.Decoder.Token()
	t.input.start = t.input.n
	return token, err
}

func Read(ctx context.Context, path string, o collection.ReadOptions) (*collection.Snapshot, error) {
	return read(ctx, path, o, defaultLimits)
}

func read(ctx context.Context, path string, o collection.ReadOptions, limits limits) (*collection.Snapshot, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	file, err := fileinput.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	digest := fileinput.NewDigestWriter()
	original := io.TeeReader(fileinput.ContextReader(ctx, file), digest)
	input, err := fileinput.Decompress(original)
	if err != nil {
		return nil, fmt.Errorf("read gramps XML gzip: %w", err)
	}
	s := collection.NewSnapshot(collection.Origin{Format: "gramps"})
	d := &decoder{b: collection.NewBuilder(s, limits.decoded), counts: map[string]int{}, skipped: map[string]int{}, textLimit: limits.text}
	text := bufio.NewReader(&limitedReader{r: input, n: maxXMLBytes})
	if bom, _ := text.Peek(3); bytes.Equal(bom, []byte{0xef, 0xbb, 0xbf}) {
		_, _ = text.Discard(3) // The peeked bytes are buffered, so discarding them cannot fail.
	}
	if err := d.stream(ctx, text); err != nil {
		return nil, err
	}
	if _, err := io.Copy(io.Discard, original); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sum := digest.Digest()
	s.Origin = collection.Origin{Format: "gramps", Path: path, SHA256: sum.SHA256, Bytes: sum.Bytes}
	d.primaryEvents(s)
	if _, err := d.b.Snapshot(); err != nil {
		return nil, err
	}
	if err := s.Finish(ctx, o, "gramps XML changed during reading"); err != nil {
		return nil, err
	}
	return s, nil
}

// stream decodes the root, then each top-level section's objects one by one.
func (d *decoder) stream(ctx context.Context, input *bufio.Reader) error {
	limited := &tokenLimiter{r: input, limit: d.textLimit}
	decoder := tokens{Decoder: xml.NewDecoder(limited), input: limited}
	root, err := nextStart(decoder)
	if err != nil {
		return err
	}
	if root.Name.Local != "database" || !strings.HasPrefix(root.Name.Space, namespace) {
		return errors.New("not a Gramps XML database: expected a Gramps namespace database root")
	}
	for {
		section, err := nextStart(decoder)
		if errors.Is(err, errEnd) {
			break
		}
		if err != nil {
			return err
		}
		if section.Name.Local == "header" {
			d.elements = 0
			if _, err := d.readNode(decoder, section, 1); err != nil {
				return err
			}
			continue
		}
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			start, err := nextStart(decoder)
			if errors.Is(err, errEnd) {
				break
			}
			if err != nil {
				return err
			}
			d.elements = 0
			object, err := d.readNode(decoder, start, 2)
			if err != nil {
				return err
			}
			if err := d.object(section.Name.Local, object); err != nil {
				return err
			}
			if err := d.b.Err(); err != nil {
				return err
			}
		}
	}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read gramps XML: %w", err)
		}
		if _, ok := token.(xml.StartElement); ok || isText(token) {
			return errors.New("gramps XML has content after the database root")
		}
	}
}

func isText(token xml.Token) bool {
	text, ok := token.(xml.CharData)
	return ok && strings.TrimSpace(string(text)) != ""
}

var errEnd = errors.New("end of element")

// nextStart returns the next child element, or errEnd at its parent's end.
func nextStart(decoder tokens) (xml.StartElement, error) {
	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return xml.StartElement{}, errors.New("gramps XML ended before its database root closed")
			}
			return xml.StartElement{}, fmt.Errorf("read gramps XML: %w", err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			return token, nil
		case xml.EndElement:
			return xml.StartElement{}, errEnd
		default:
			if isText(token) {
				return xml.StartElement{}, errors.New("gramps XML has text outside an object")
			}
		}
	}
}

// readNode reads one element and its descendants, counting them toward the
// element limit of the object being decoded.
func (d *decoder) readNode(decoder tokens, start xml.StartElement, depth int) (*node, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("gramps XML nests elements deeper than %d", maxDepth)
	}
	if d.elements++; d.elements > maxObjectElements {
		return nil, fmt.Errorf("gramps XML object has more than %d elements", maxObjectElements)
	}
	n := &node{Tag: start.Name.Local}
	for _, attr := range start.Attr {
		if attr.Name.Space == "xmlns" || attr.Name.Space == "" && attr.Name.Local == "xmlns" {
			continue
		}
		if n.Attrs == nil {
			n.Attrs = map[string]string{}
		}
		key := attr.Name.Local
		if attr.Name.Space != "" {
			key = attr.Name.Space + " " + key
		}
		n.Attrs[key] = attr.Value
	}
	var text strings.Builder
	for {
		token, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("read gramps XML %s: %w", n.Tag, err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			child, err := d.readNode(decoder, token, depth+1)
			if err != nil {
				return nil, err
			}
			n.Children = append(n.Children, child)
		case xml.CharData:
			if int64(text.Len()+len(token)) > d.textLimit {
				return nil, fmt.Errorf("gramps XML %s text exceeds %d bytes", n.Tag, d.textLimit)
			}
			text.Write(token)
		case xml.EndElement:
			// Whitespace between child elements is layout, not content.
			if len(n.Children) == 0 || strings.TrimSpace(text.String()) != "" {
				n.Text = text.String()
			}
			return n, nil
		}
	}
}
