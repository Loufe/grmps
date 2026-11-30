package grampsxml

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

const root = `<database xmlns="http://gramps-project.org/xml/1.7.2/">`

// manyNotes is many small primary objects; oneLargePerson is one object with
// many media references.
func manyNotes(count int) string {
	var text strings.Builder
	text.WriteString(root + "<notes>")
	for i := range count {
		fmt.Fprintf(&text, `<note handle="_n%d" id="N%d" type="General"><text>Synthetic note %d</text></note>`, i, i, i)
	}
	text.WriteString("</notes></database>")
	return text.String()
}

func oneLargePerson(count int) string {
	var text strings.Builder
	text.WriteString(root + `<people><person handle="_p1"><name><first>Alex</first><surname>Example</surname></name>`)
	for range count {
		text.WriteString(`<objref hlink="_m1"><region corner1_x="0" corner1_y="0" corner2_x="50" corner2_y="50"/></objref>`)
	}
	text.WriteString(`</person></people><objects><object handle="_m1"><file src="scan.jpg"/></object></objects></database>`)
	return text.String()
}

func TestReadEnforcesLimits(t *testing.T) {
	small := func(records, links int) limits {
		return limits{text: maxTextBytes, decoded: collection.Limits{Records: records, Links: links}}
	}
	notes := write(t, "notes.gramps", gzipped(t, manyNotes(100)))
	if _, err := read(t.Context(), notes, collection.ReadOptions{}, small(100, 0)); err != nil {
		t.Fatalf("records at the cap refused: %v", err)
	}
	if s, err := read(t.Context(), notes, collection.ReadOptions{}, small(99, 0)); s != nil || err == nil || err.Error() != "gramps collection has more than 99 records" {
		t.Fatalf("records over the cap accepted: %v", err)
	}
	// The person links its name and each media reference.
	person := write(t, "person.gramps", gzipped(t, oneLargePerson(50)))
	if _, err := read(t.Context(), person, collection.ReadOptions{}, small(3, 51)); err != nil {
		t.Fatalf("links at the cap refused: %v", err)
	}
	if s, err := read(t.Context(), person, collection.ReadOptions{}, small(3, 50)); s != nil || err == nil || err.Error() != "gramps collection has more than 50 links" {
		t.Fatalf("links over the cap accepted: %v", err)
	}
}

func TestReadBoundsSkippedKinds(t *testing.T) {
	kinds := func(count int) string {
		var text strings.Builder
		text.WriteString(root + "<tags>")
		for i := range count {
			fmt.Fprintf(&text, "<kind%d/>", i)
		}
		text.WriteString("</tags></database>")
		return text.String()
	}
	if _, err := Read(t.Context(), write(t, "fits.gramps", gzipped(t, kinds(maxSkippedKinds))), collection.ReadOptions{}); err != nil {
		t.Fatalf("skipped kinds at the limit refused: %v", err)
	}
	if s, err := Read(t.Context(), write(t, "many.gramps", gzipped(t, kinds(maxSkippedKinds+1))), collection.ReadOptions{}); s != nil || err == nil || !strings.Contains(err.Error(), "kinds of unconverted object") {
		t.Fatalf("skipped kinds over the limit accepted: %v", err)
	}
}

// One object is read whole before its records are counted, so its elements
// are bounded while it is read.
func TestReadBoundsObjectElements(t *testing.T) {
	// The person, its name, first name and surname, plus a reference and region per copy.
	fits := (maxObjectElements - 4) / 2
	if _, err := Read(t.Context(), write(t, "fits.gramps", gzipped(t, oneLargePerson(fits))), collection.ReadOptions{}); err != nil {
		t.Fatalf("object at the element limit refused: %v", err)
	}
	path := write(t, "large.gramps", gzipped(t, oneLargePerson(4*maxObjectElements)))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	s, err := Read(t.Context(), path, collection.ReadOptions{})
	runtime.ReadMemStats(&after)
	if s != nil || err == nil || !strings.Contains(err.Error(), fmt.Sprintf("more than %d elements", maxObjectElements)) {
		t.Fatalf("object over the element limit accepted: %v", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 256<<20 {
		t.Fatalf("element limit enforced too late: allocated %d bytes", allocated)
	}
}

func TestReadBoundsElementText(t *testing.T) {
	note := func(text string) string {
		return root + `<notes><note handle="_n1"><text>` + text + `</text></note></notes></database>`
	}
	const limit = 64 << 10
	half := strings.Repeat("x", limit/2+1)
	for name, test := range map[string]struct{ text, want string }{
		"text run":      {note(strings.Repeat("x", limit+1)), "token exceeds"},
		"attribute":     {root + `<notes><note handle="_n1" type="` + strings.Repeat("x", limit+1) + `"/></notes></database>`, "token exceeds"},
		"comment":       {root + "<!--" + strings.Repeat("x", limit+1) + "--></database>", "token exceeds"},
		"split element": {note(half + "<![CDATA[" + half + "]]>"), "text exceeds"},
	} {
		path := write(t, "tree.gramps", gzipped(t, test.text))
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := read(t.Context(), path, collection.ReadOptions{}, limits{text: limit, decoded: defaultLimits.decoded})
		runtime.ReadMemStats(&after)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%s: got %v, want %q", name, err, test.want)
		}
		if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 8*limit+1<<20 {
			t.Fatalf("%s: allocated %d bytes before rejecting the element", name, allocated)
		}
	}
	if s, err := read(t.Context(), write(t, "tree.gramps", gzipped(t, note(half))), collection.ReadOptions{}, limits{text: limit, decoded: defaultLimits.decoded}); err != nil || len(s.Records[0].Note.Text) != len(half) {
		t.Fatal("text within the limit rejected", err)
	}
}

func FuzzRead(f *testing.F) {
	for _, text := range []string{"", fixture, manyNotes(3), oneLargePerson(3), root + "</database>", root + `<notes><note handle="_n"><text><![CDATA[a]]>b</text></note></notes></database>`, "\xef\xbb\xbf" + root + "</database>"} {
		f.Add([]byte(text), false)
		f.Add([]byte(text), true)
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, body []byte, packed bool) {
		if len(body) > 256<<10 {
			t.Skip()
		}
		data := body
		if packed {
			data = gzipped(t, string(body))
		}
		path := filepath.Join(dir, "fuzz.gramps")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		s, err := Read(context.Background(), path, collection.ReadOptions{})
		runtime.ReadMemStats(&after)
		if allocated, limit := after.TotalAlloc-before.TotalAlloc, uint64(512*len(body)+8<<20); allocated > limit {
			t.Fatalf("Read allocated %d bytes for %d XML bytes (limit %d)", allocated, len(body), limit)
		}
		if err == nil && (s == nil || s.Origin.Bytes != int64(len(data)) || s.Origin.Format != "gramps") {
			t.Fatal("successful read lost input identity")
		}
		runtime.KeepAlive(s)
	})
}
