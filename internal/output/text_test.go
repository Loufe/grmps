package output

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
)

func TestLayoutAlignsAndEscapesCells(t *testing.T) {
	var out bytes.Buffer
	p := NewText(&out)
	p.Fields(Field("ID", "I1"), Field("Name", "A\tB"))
	p.Section("Events", 1, func(p *Layout) {
		p.Table([]string{"ID", "Date"}, [][]string{{"E1", "about 1907-06"}})
	})
	const want = "ID:   I1\nName: A\\u0009B\nEvents (1):\n  ID  Date\n  E1  about 1907-06\n"
	if p.Err() != nil || out.String() != want {
		t.Fatalf("layout = %q, err = %v", out.String(), p.Err())
	}
}

func BenchmarkTextNestedDescription(b *testing.B) {
	for _, depth := range []int{4, 12, 18} {
		b.Run("depth="+strconv.Itoa(depth), func(b *testing.B) {
			formatter, err := New(Options{Format: "text"})
			if err != nil {
				b.Fatal(err)
			}
			body := NativeData(`[{"name":"Example",` + strings.Repeat(`"detail":{`, depth) + `"value":"end"` + strings.Repeat(`}`, depth) + `}]`)
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				if err := formatter.Write(ctx, io.Discard, body); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

type fragmentedText []string

func (f fragmentedText) RenderText(p *Layout) {
	p.Raw(func(w io.Writer) error {
		for _, chunk := range f {
			if _, err := io.WriteString(w, chunk); err != nil {
				return err
			}
		}
		return nil
	})
}

type shortTextWriter struct{}

func (shortTextWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }

func TestLayoutIndentsLogicalLinesAndReportsShortWrites(t *testing.T) {
	var out bytes.Buffer
	p := NewText(&out)
	p.Indent(func(p *Layout) {
		p.Document(fragmentedText{"first", " line\nsecond", " line\n"})
	})
	if want := "  first line\n  second line\n"; p.Err() != nil || out.String() != want {
		t.Fatalf("indented fragments = %q, err = %v", out.String(), p.Err())
	}
	short := NewText(shortTextWriter{})
	short.Indent(func(p *Layout) { p.Document(fragmentedText{"short write\n"}) })
	if !errors.Is(short.Err(), io.ErrShortWrite) {
		t.Fatalf("short write error = %v", short.Err())
	}
}

func TestLayoutBlockPreservesParagraphsAcrossLineEndings(t *testing.T) {
	var out bytes.Buffer
	p := NewText(&out)
	p.Block("first\r\n\r\nsecond\r\nthird\r")
	if want := "first\n\nsecond\nthird\\u000d\n"; p.Err() != nil || out.String() != want {
		t.Fatalf("block = %q, err = %v", out.String(), p.Err())
	}
}
