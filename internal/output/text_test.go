package output

import (
	"bytes"
	"context"
	"io"
	"strconv"
	"strings"
	"testing"
)

func renderedText(t *testing.T, input string) string {
	t.Helper()
	formatter, err := New(Options{Format: "text"})
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err := formatter.Write(context.Background(), &buffer, []byte(input)); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

func TestTextRecordListView(t *testing.T) {
	got := renderedText(t, `{"records":[{"handle":"h1","gramps_id":"I1","name":"Alice Example","sex":"female","birth":"1880-03-12, Example town"},{"handle":"h2","gramps_id":"I2","name":"Bob\nExample","future":9007199254740993}],"count":2,"total":9,"complete":false,"page":1,"page_size":2,"next_page":2}`)
	want := "ID  name              birth                     future            sex\n" +
		"I1  Alice Example     1880-03-12, Example town                    female\n" +
		"I2  Bob\\u000aExample                            9007199254740993\n" +
		"Page 1: 2 of 9 records, incomplete; next page 2\n"
	if got != want {
		t.Fatalf("record list:\n%s\nwant:\n%s", got, want)
	}
}

func TestTextRecordShowView(t *testing.T) {
	got := renderedText(t, `{"handle":"p1","gramps_id":"I1","name":"Alice Example","gender":"female","note_list":["n1"],"section_status":{"events":{"complete":true}},
		"primary_name":{"name":"Alice Example","type":"Birth Name","evidence":[{"handle":"c1","gramps_id":"C1","page":"Folio 3","source":{"handle":"s1","gramps_id":"S1","title":"Parish register"},"confidence":"high"}]},
		"events":{"records":[{"event":{"handle":"e1","gramps_id":"E1","type":"Birth","date":"1880-03-12","place":{"handle":"pl1","gramps_id":"P1","name":"Example town"}},"primary":"birth","reference":{"ref":"e1","role":"Primary","note_list":[]}}],"count":1,"total":2,"complete":false},
		"notes":{"records":[{"handle":"n1","gramps_id":"N1","type":"Research","text":"Check the register"}],"count":1,"total":1,"complete":true},
		"evidence":{"records":[],"count":0,"total":0,"complete":true}}`)
	want := "ID:       I1\n" +
		"name:     Alice Example\n" +
		"evidence: none\n" +
		"gender:   female\n" +
		"events (1 of 2, incomplete):\n" +
		"  E1 Birth, 1880-03-12, P1 Example town (primary birth, role Primary)\n" +
		"notes (1):\n" +
		"  ID  type      text\n" +
		"  N1  Research  Check the register\n" +
		"primary name:\n" +
		"  Alice Example, Birth Name\n" +
		"    evidence: C1 Folio 3, S1 Parish register (confidence high)\n"
	if got != want {
		t.Fatalf("record show:\n%s\nwant:\n%s", got, want)
	}
}

func TestTextCollectionRecordView(t *testing.T) {
	got := renderedText(t, `{"person":{"ref":"person:1","name":"Alice Example","sex_code":1,"birth":{"raw":"D.+18800000.A+00000000..","kind":"components","format_code":"D","modifier_code":".","first":{"sign_code":"+","year":1880,"month":null,"day":null,"flags_raw":".A"}}},"complete":true,
		"events":[{"ref":"event:7","kind":"event","type":"Birth","raw":{"EventID":7},"citations":[{"citation":{"ref":"citation:30","kind":"citation","label":"Birth entry"},"metadata":{"LinkID":1,"Quality":3}}]}],
		"diagnostics":[]}`)
	want := "complete:    true\n" +
		"diagnostics: none\n" +
		"person:      person:1 Alice Example (birth about 1880)\n" +
		"events (1):\n" +
		"  event:7 Birth\n" +
		"    citations: citation:30 Birth entry\n"
	if got != want {
		t.Fatalf("collection record:\n%s\nwant:\n%s", got, want)
	}
}

func TestTextStatusView(t *testing.T) {
	got := renderedText(t, `{"gramps":{"version":"6.0.8"},"gramps_webapi":{"version":"3.23.1","schema":"21"},"database":{"name":"Example tree","type":"sqlite"},"default_person":"h1","object_counts":{"people":12,"families":4}}`)
	want := "versions:\n" +
		"  gramps:        6.0.8\n" +
		"  gramps webapi: 3.23.1 (schema 21)\n" +
		"database:       Example tree, sqlite\n" +
		"default person: h1\n" +
		"object counts:\n" +
		"  families: 4\n" +
		"  people:   12\n"
	if got != want {
		t.Fatalf("status:\n%s\nwant:\n%s", got, want)
	}
}

func TestTextOutputKeepsOtherResultsReadable(t *testing.T) {
	got := renderedText(t, `{"outcome":"created","verified":true,"affected":[{"handle":"s1","gramps_id":"S1","outcome":"created"}],"context":{},"rules":[],"future":{"value":"preserved"}}`)
	for _, want := range []string{"outcome:  created", "verified: true", "context:  none", "rules:    none", "affected (1):\n  ID  outcome\n  S1  created\n", "future:\n  value: preserved\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("text output missing %q:\n%s", want, got)
		}
	}
	formatter, err := New(Options{Format: "text", Query: ".records[].future"})
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err := formatter.Write(context.Background(), &buffer, []byte(`{"records":[{"future":9007199254740993}]}`)); err != nil || buffer.String() != "9007199254740993\n" {
		t.Fatal(buffer.String(), err)
	}
}

func TestTextCollectionGrampsXMLDates(t *testing.T) {
	got := renderedText(t, `{"birth":{"raw":"<dateval val=\"1880-03-12\"/>","kind":"gramps","text":"1880-03-12"},"person":{"ref":"person:I1","name":"Alice Example","birth":{"raw":"<dateval val=\"1880\" type=\"about\"/>","kind":"gramps","text":"about 1880"}}}`)
	want := "birth:  1880-03-12\n" +
		"person: person:I1 Alice Example (birth about 1880)\n"
	if got != want {
		t.Fatalf("Gramps XML dates:\n%s\nwant:\n%s", got, want)
	}
}

func TestTextNativeDatesAndHiddenMarkers(t *testing.T) {
	got := renderedText(t, `{"_class":"Event","gramps_id":"E1","record_hash":"sha256:abc","gender":1,"date":{"_class":"Date","calendar":0,"modifier":3,"quality":0,"dateval":[0,6,1907,false],"newyear":0,"sortval":0,"text":""},"event":{"gramps_id":"E2","type":"Death","date":{"modifier":6,"dateval":[0,0,0,false],"text":"spring"}}}`)
	want := "ID:     E1\n" +
		"date:   about 1907-06\n" +
		"event:  E2 Death, spring\n" +
		"gender: male\n"
	if got != want {
		t.Fatalf("native dates:\n%s\nwant:\n%s", got, want)
	}
}

func TestTextNestedDescription(t *testing.T) {
	got := renderedText(t, `[{"name":"Example","detail":{"location":{"town":"Exampleville"}}}]`)
	want := "Example (detail location town Exampleville)\n"
	if got != want {
		t.Fatalf("nested description: %q, want %q", got, want)
	}
}

func BenchmarkTextNestedDescription(b *testing.B) {
	for _, depth := range []int{4, 12, 18} {
		b.Run("depth="+strconv.Itoa(depth), func(b *testing.B) {
			formatter, err := New(Options{Format: "text"})
			if err != nil {
				b.Fatal(err)
			}
			body := []byte(`[{"name":"Example",` + strings.Repeat(`"detail":{`, depth) + `"value":"end"` + strings.Repeat(`}`, depth) + `}]`)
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

func TestTextHistoryTransactions(t *testing.T) {
	connection := `"connection":{"id":7,"timestamp":1767268800.1,"user":{"full_name":"Example User","name":"example"}}`
	got := renderedText(t, `{"records":[{"changes":[{"id":1,"obj_class":"Event","obj_handle":"e1","ref_handle":null,"timestamp":1767268800.2,"trans_type":0},{"id":2,"obj_class":"Person","obj_handle":"p1","ref_handle":null,"timestamp":1767268800.2,"trans_type":1},{"id":3,"obj_class":"Event","obj_handle":"e2","ref_handle":null,"timestamp":1767268800.2,"trans_type":0}],`+connection+`,"description":"Add Event","first":1,"id":7,"last":3,"timestamp":1767268800.5,"undo":false}],"count":1,"total":7,"complete":false,"page":1,"page_size":1,"next_page":2}`)
	want := "description  changes                         id  time                     user\n" +
		"Add Event    added Event ×2, updated Person  7   2026-01-01 12:00:00 UTC  example\n" +
		"Page 1: 1 of 7 records, incomplete; next page 2\n"
	if got != want {
		t.Fatalf("history list:\n%s\nwant:\n%s", got, want)
	}
	got = renderedText(t, `{"changes":[{"id":1,"obj_class":"Note","obj_handle":"n1","trans_type":1,"timestamp":1767268800.2,"old_data":{"handle":"n1","gramps_id":"N1","change":1,"type":{"string":"Source Text"},"text":{"string":"Example"}},"new_data":{"handle":"n1","gramps_id":"N1","change":2,"type":{"string":"Source text"},"text":{"string":""}}},{"id":2,"obj_class":"Note","obj_handle":"n2","trans_type":2,"timestamp":1767268800.2,"old_data":{"handle":"n2","gramps_id":"N2"},"new_data":null}],`+connection+`,"description":"Edit Note","first":1,"id":7,"last":2,"timestamp":1767268800.5,"undo":true}`)
	want = "description: Edit Note\n" +
		"id:          7\n" +
		"time:        2026-01-01 12:00:00 UTC\n" +
		"undo:        true\n" +
		"user:        example\n" +
		"changes (2):\n" +
		"  N1 Note updated\n" +
		"    fields: text.string (from Example, to \"\"); type.string (from Source Text, to Source text)\n" +
		"  N2 Note deleted\n"
	if got != want {
		t.Fatalf("history get:\n%s\nwant:\n%s", got, want)
	}
}
