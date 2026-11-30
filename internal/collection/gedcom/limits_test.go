package gedcom

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
)

func nestedSources(levels, payloadBytes int) string {
	var text strings.Builder
	text.WriteString("0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @I1@ INDI\n")
	for level := 1; level <= levels; level++ {
		fmt.Fprintf(&text, "%d SOUR %s\n", level, strings.Repeat("x", payloadBytes))
	}
	text.WriteString("0 TRLR\n")
	return text.String()
}

func TestNestedSourcesKeepNativeRanges(t *testing.T) {
	s, err := Read(t.Context(), input(t, nestedSources(98, 50<<10)), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Records) != 197 {
		t.Fatalf("nested sources lost: got %d records, want person plus 98 source/citation pairs", len(s.Records))
	}
	for _, record := range s.Records {
		if len(record.Raw.String("GEDCOM")) > 64 {
			t.Fatal("native subtree was copied into a record")
		}
	}
}

func TestMediaFilesShareParsedPrivacy(t *testing.T) {
	var records strings.Builder
	records.WriteString("0 @I1@ INDI\n1 OBJE\n2 RESN ")
	records.WriteString(strings.Repeat(" ", 128<<10))
	records.WriteString("privacy\n")
	for range 2000 {
		records.WriteString("2 FILE example.jpg\n")
	}
	s, err := Read(t.Context(), input(t, integrationDocument("7.0", records.String())), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Media) != 2000 {
		t.Fatalf("media files lost: got %d, want 2000", len(s.Media))
	}
	for _, record := range s.Records {
		if record.Kind == "media" && !record.Private {
			t.Fatal("shared privacy was lost", record.Ref)
		}
	}
}

func TestExtractedNativeRangesSurviveBundleRoundTrip(t *testing.T) {
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 NOTE Note text\n1 _CUSTOM opaque\n2 _DETAIL qualification\n0 @I2@ INDI\n1 NAME Unselected /Example/\n")
	bundle, err := s.Extract(t.Context(), collection.Selection{People: []string{"person:@I1@"}, MaxPeople: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Tables) != 1 || bundle.Tables[0].Name != "GEDCOMLines" || len(bundle.Tables[0].Rows) != 1 || strings.Count(bundle.Tables[0].Rows[0].String("Text"), "\n") != 4 {
		t.Fatalf("native lines were duplicated or lost: %+v", bundle.Tables)
	}
	var encoded bytes.Buffer
	if err := collection.EncodeBundle(t.Context(), &encoded, bundle); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(encoded.String(), "Unselected") || strings.Contains(encoded.String(), "OriginalBytes") {
		t.Fatal("bundle retained unrelated source records")
	}
	loaded, err := collection.LoadBundle(t.Context(), input(t, encoded.String()))
	if err != nil {
		t.Fatal(err)
	}
	restored, err := loaded.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	person, err := restored.Get("person:@I1@")
	if err != nil {
		t.Fatal(err)
	}
	if text := nativeText(t, restored, person.Raw); !strings.Contains(text, "2 _DETAIL qualification") {
		t.Fatalf("bundle lost native evidence: %s", text)
	}
}

func FuzzRead(f *testing.F) {
	for _, text := range []string{"", fixture, nestedSources(98, 64), "0 HEAD\r1 GEDC\r2 VERS 7.0\r0 TRLR\r", "0 HEAD\n1 GEDC\n2 VERS 5.5.1\n1 CHAR ANSI\n0 @I1@ INDI\n1 NAME \xc9va /Example/\n0 TRLR\n", "0 HEAD\n1 GEDC\n2 VERS 5.5\n1 CHAR ANSEL\n0 @I1@ INDI\n1 NAME \xe2Eva /\xa1ode\xe8e/\n0 TRLR\n", "\xff\xfe0\x00 \x00H\x00E\x00A\x00D\x00\n\x00", "\xff"} {
		f.Add([]byte(text))
	}
	path := filepath.Join(f.TempDir(), "fuzz.ged")
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 256<<10 {
			t.Skip()
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		s, err := Read(context.Background(), path, collection.ReadOptions{})
		if err == nil && (s == nil || s.Origin.Bytes != int64(len(body))) {
			t.Fatal("successful read lost input identity")
		}
	})
}

func FuzzParseLine(f *testing.F) {
	for _, line := range []string{"", "0 @I1@ INDI", "1 NAME Alex /Example/", "99 SOUR inline", "1  NOTE  text", "0 @N 1@ NOTE text"} {
		f.Add(line)
	}
	f.Fuzz(func(t *testing.T, line string) {
		if len(line) > 256<<10 {
			t.Skip()
		}
		n, err := parseLine(line, 17)
		if err == nil && (n == nil || n.Level < 0 || n.Level > 99 || n.Line != 17 || n.Tag == "") {
			t.Fatal("successful parse lost line structure")
		}
	})
}

func TestReadEnforcesLimits(t *testing.T) {
	path := input(t, fixture)
	small := func(input int64, records, links int) limits {
		return limits{input: input, decoded: collection.Limits{Records: records, Links: links}}
	}
	if _, err := read(t.Context(), path, collection.ReadOptions{}, small(int64(len(fixture)), 1000, 1000)); err != nil {
		t.Fatalf("input at the cap refused: %v", err)
	}
	if s, err := read(t.Context(), path, collection.ReadOptions{}, small(int64(len(fixture))-1, 1000, 1000)); s != nil || !errors.Is(err, fileinput.ErrTooLarge) {
		t.Fatalf("input over the cap accepted: %v", err)
	}
	places := input(t, integrationDocument("7.0", "0 @I1@ INDI\n1 BIRT\n2 PLAC "+strings.Repeat("Town,", 20000)+"Country\n"))
	if s, err := read(t.Context(), places, collection.ReadOptions{}, small(defaultLimits.input, 100, 1000)); s != nil || err == nil || err.Error() != "gedcom collection has more than 100 records" {
		t.Fatalf("jurisdiction expansion bypassed the record limit: %v", err)
	}
	// Every pointer to a multi-file record links all of its files.
	shared := "0 @M1@ OBJE\n" + strings.Repeat("1 FILE example.jpg\n", 50) + "0 @I1@ INDI\n" + strings.Repeat("1 OBJE @M1@\n", 50)
	if s, err := read(t.Context(), input(t, integrationDocument("7.0", shared)), collection.ReadOptions{}, small(defaultLimits.input, 1000, 1000)); s != nil || err == nil || err.Error() != "gedcom collection has more than 1000 links" {
		t.Fatalf("shared media fan-out bypassed the link limit: %v", err)
	}
}

func TestCompactLinesRoundTripRanges(t *testing.T) {
	s := integrationRead(t, "5.5.1", "0 @I1@ INDI\n1 NAME Alex /Example/\n\n1 _CUSTOM opaque\n0 @I2@ INDI\n1 NAME Sam /Example/\n1 _CUSTOM other\n0 @I3@ INDI\n1 NAME Unselected /Example/\n")
	bundle, err := s.Extract(t.Context(), collection.Selection{People: []string{"person:@I1@", "person:@I2@"}, MaxPeople: 2})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := bundle.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"person:@I1@", "person:@I2@"} {
		original, _ := s.Get(ref)
		copied, err := restored.Get(ref)
		if err != nil {
			t.Fatal(err)
		}
		if want, got := nativeText(t, s, original.Raw), nativeText(t, restored, copied.Raw); got != want || !strings.Contains(got, "_CUSTOM") {
			t.Fatalf("%s native lines changed in bundle: got %q, want %q", ref, got, want)
		}
	}
	if text, _ := collection.GEDCOMText(bundle.Tables, collection.GEDCOMRange{FirstLine: 1, LastLine: 20}); strings.Contains(text, "Unselected") {
		t.Fatal("bundle retained unselected lines")
	}
}
