package rootsmagic

import (
	"encoding/base64"
	"runtime"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func TestXMLFieldsBoundsValuesAndFieldCount(t *testing.T) {
	for _, value := range []any{
		strings.Repeat("x", maxValueBytes+1),
		collection.Blob{Base64: strings.Repeat("A", base64.StdEncoding.EncodedLen(maxValueBytes)+1)},
		"<Root><Fields>" + strings.Repeat("<Field/>", maxXMLFields+1) + "</Fields></Root>",
		strings.Repeat("<Root>", 129) + strings.Repeat("</Root>", 129),
	} {
		if _, err := xmlFields(value); err == nil {
			t.Fatal("oversized XML accepted")
		}
	}
	s := fuzzSnapshot("<Root><Fields><Field><Name>Author</Name><Value>Example archive</Value></Field></Fields></Root>")
	if err := decode(collection.NewBuilder(s, decodedLimits), s.Tables, &readBudget{remaining: 1}); err == nil || !strings.Contains(err.Error(), "retained data limit") {
		t.Fatal("decoded XML bypassed the retained-data limit", err)
	}
}

func fuzzSnapshot(value any) *collection.Snapshot {
	return &collection.Snapshot{Complete: true, Tables: []collection.Table{
		{Name: "PersonTable", Columns: []string{"PersonID"}, Rows: []collection.Row{{"PersonID": int64(1)}}},
		{Name: "NameTable", Columns: []string{"NameID", "OwnerID", "Given", "Surname"}},
		{Name: "FamilyTable", Columns: []string{"FamilyID", "FatherID", "MotherID"}},
		{Name: "ChildTable", Columns: []string{"RecID", "ChildID", "FamilyID"}},
		{Name: "SourceTable", Rows: []collection.Row{{"SourceID": int64(1), "Fields": value}}},
	}}
}

func FuzzDecodeXMLFields(f *testing.F) {
	for _, text := range []string{"", "<broken", "<Root/>", "<Root><Fields><Field><Name>Page</Name><Value>42</Value></Field></Fields></Root>", "<Root><Fields>" + strings.Repeat("<Field/>", 100) + "</Fields></Root>"} {
		f.Add([]byte(text), false)
		f.Add([]byte(base64.StdEncoding.EncodeToString([]byte(text))), true)
	}
	f.Fuzz(func(t *testing.T, data []byte, blob bool) {
		if len(data) > 64<<10 {
			t.Skip()
		}
		var value any = string(data)
		if blob {
			value = collection.Blob{Base64: string(data)}
		}
		s := fuzzSnapshot(value)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, _ = xmlFields(value)
		_ = decode(collection.NewBuilder(s, decodedLimits), s.Tables, newReadBudget())
		runtime.ReadMemStats(&after)
		if allocated, limit := after.TotalAlloc-before.TotalAlloc, uint64(512*len(data)+(2<<20)); allocated > limit {
			t.Fatalf("decoding %d bytes allocated %d bytes (limit %d)", len(data), allocated, limit)
		}
	})
}
