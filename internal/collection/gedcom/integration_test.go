package gedcom

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func integrationDocument(version, records string) string {
	header := "0 HEAD\n1 GEDC\n2 VERS " + version + "\n"
	if version == "5.5.1" {
		header += "2 FORM LINEAGE-LINKED\n1 CHAR UTF-8\n"
	}
	return header + records + "0 TRLR\n"
}

func integrationRead(t *testing.T, version, records string) *collection.Snapshot {
	t.Helper()
	s, err := Read(context.Background(), input(t, integrationDocument(version, records)), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func integrationLinked(t *testing.T, s *collection.Snapshot, owner, kind string) *collection.Record {
	t.Helper()
	var result *collection.Record
	for _, link := range s.Outgoing(owner) {
		if link.Kind != kind {
			continue
		}
		if result != nil {
			t.Fatalf("%s has multiple %s links", owner, kind)
		}
		var err error
		result, err = s.Get(link.To)
		if err != nil {
			t.Fatal(err)
		}
	}
	if result == nil {
		t.Fatalf("%s has no %s link; diagnostics: %+v", owner, kind, s.Diagnostics)
	}
	return result
}

// GEDCOM 7 doubles only the first @ on each physical text line; 5.5.1
// doubles every @. CONT and CONC carry text, even when it resembles a pointer.
func TestIntegrationTextEscapes(t *testing.T) {
	cases := []struct {
		version string
		note    string
		want    string
	}{
		{"5.5.1", "1 NOTE @@opening email me@@example.org and literal @@@@\n2 CONT @@I1@@ is text, not a reference\n2 CONC , then @@closing\n", "@opening email me@example.org and literal @@\n@I1@ is text, not a reference, then @closing"},
		{"7.0", "1 NOTE @@opening email me@example.org and literal @@\n2 CONT @@I1@ is text, not a reference\n2 CONT interior @@ stays doubled\n", "@opening email me@example.org and literal @@\n@I1@ is text, not a reference\ninterior @@ stays doubled"},
	}
	for _, tc := range cases {
		t.Run(tc.version, func(t *testing.T) {
			s := integrationRead(t, tc.version, "0 @I1@ INDI\n1 NAME Alex /Example/\n"+tc.note)
			note := integrationLinked(t, s, "person:@I1@", "note")
			if got := note.Note.Text; got != tc.want {
				t.Errorf("note = %q, want %q", got, tc.want)
			}
			if !s.Complete {
				t.Errorf("valid text reported incomplete: %+v", s.Diagnostics)
			}
		})
	}
}

func TestIntegrationNamePayloadSuffix(t *testing.T) {
	for _, version := range []string{"5.5.1", "7.0"} {
		t.Run(version, func(t *testing.T) {
			s := integrationRead(t, version, "0 @I1@ INDI\n1 NAME John /Example/ Jr.\n0 @I2@ INDI\n1 NAME Jane /Example/ PhD\n2 NSFX PhD\n")
			for _, tc := range []struct{ ref, given, suffix string }{{"person:@I1@", "John", "Jr."}, {"person:@I2@", "Jane", "PhD"}} {
				name := integrationLinked(t, s, tc.ref, "name")
				if name.Name.Given != tc.given || name.Name.Surname != "Example" || name.Name.Suffix != tc.suffix {
					t.Errorf("%s name = %+v, want given %q, surname Example, suffix %q", tc.ref, name.Name, tc.given, tc.suffix)
				}
			}
		})
	}
}

func TestIntegrationDatesSupportYearFilters(t *testing.T) {
	for _, version := range []string{"5.5.1", "7.0"} {
		t.Run(version, func(t *testing.T) {
			s := integrationRead(t, version, "0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 DATE 1 JAN 1900\n1 DEAT\n2 DATE ABT 1980\n0 @I2@ INDI\n1 NAME Pat /Example/\n1 BIRT\n2 DATE 2 FEB 1901\n")
			for _, tc := range []struct {
				birth, death int
				want         string
			}{{1900, 0, "person:@I1@"}, {0, 1980, "person:@I1@"}, {1900, 1980, "person:@I1@"}, {1901, 0, "person:@I2@"}} {
				page, err := s.People(context.Background(), collection.PeopleOptions{Page: 1, PageSize: 10, All: true, Full: true, BirthYear: tc.birth, DeathYear: tc.death})
				if err != nil {
					t.Fatal(err)
				}
				if page.Total != 1 || page.Count != 1 || len(page.Records) != 1 {
					t.Errorf("birth %d death %d: got %+v, want exactly %s", tc.birth, tc.death, page, tc.want)
					continue
				}
				if got := page.Records[0].(collection.Record).Ref; got != tc.want {
					t.Errorf("filtered person = %s, want %s", got, tc.want)
				}
			}
			birth := integrationLinked(t, s, "person:@I2@", "event")
			if birth.Date == nil || birth.Date.Raw != "2 FEB 1901" || birth.Date.First == nil || birth.Date.First.Year == nil || *birth.Date.First.Year != 1901 {
				t.Errorf("original and parsed birth date not preserved: %+v", birth.Date)
			}
		})
	}
}

func TestIntegrationCRLineEndings(t *testing.T) {
	for _, version := range []string{"5.5.1", "7.0"} {
		t.Run(version, func(t *testing.T) {
			text := strings.ReplaceAll(integrationDocument(version, "0 @I1@ INDI\n1 NAME Alex /Example/\n1 NOTE first\n2 CONT second\n"), "\n", "\r")
			s, err := Read(context.Background(), input(t, text), collection.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			note := integrationLinked(t, s, "person:@I1@", "note")
			if got := note.Note.Text; got != "first\nsecond" {
				t.Errorf("note = %q", got)
			}
		})
	}
}

// GEDCOM 7 removed the old physical-line limit. Neither a scanner limit nor
// trimming payload whitespace should change a long note during inspection.
func TestIntegrationGEDCOM7LongTextPreservesWhitespace(t *testing.T) {
	first := "  prefix " + strings.Repeat("é", 40*1024) + " suffix  "
	second := "  continuation with spaces  "
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 NOTE "+first+"\n2 CONT "+second+"\n")
	note := integrationLinked(t, s, "person:@I1@", "note")
	if got, want := note.Note.Text, first+"\n"+second; got != want {
		t.Errorf("long note changed: got %d bytes, want %d", len(got), len(want))
	}
	if !s.Complete {
		t.Errorf("valid long text reported incomplete: %+v", s.Diagnostics)
	}
}

func TestIntegrationNativeEvidenceAndOriginalBytes(t *testing.T) {
	for _, version := range []string{"5.5.1", "7.0"} {
		t.Run(version, func(t *testing.T) {
			original := "\ufeff" + strings.ReplaceAll(integrationDocument(version, "0 @I1@ INDI\n1 NAME Éva /Example/\n1 _CUSTOM opaque parent\n2 _NEST retained child\n3 _DEEP retained grandchild\n"), "\n", "\r\n")
			s, err := Read(context.Background(), input(t, original), collection.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			person, err := s.Get("person:@I1@")
			if err != nil {
				t.Fatal(err)
			}
			native := nativeText(t, s, person.Raw)
			for _, want := range []string{"_CUSTOM", "opaque parent", "_NEST", "retained child", "_DEEP", "retained grandchild"} {
				if !strings.Contains(native, want) {
					t.Errorf("native record lost %q: %s", want, native)
				}
			}
			if s.Complete || len(s.Diagnostics) == 0 {
				t.Error("unsupported extension was not diagnosed")
			}
			if s.Origin.Bytes != int64(len(original)) || s.Origin.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(original))) {
				t.Errorf("origin does not describe original bytes: %+v", s.Origin)
			}
		})
	}
}

func TestIntegrationForwardReferencesKeepEvidenceOwners(t *testing.T) {
	for _, version := range []string{"5.5.1", "7.0"} {
		t.Run(version, func(t *testing.T) {
			noteTag := "NOTE"
			if version == "7.0" {
				noteTag = "SNOTE"
			}
			records := "0 @I1@ INDI\n1 NAME Alex /Example/\n2 " + noteTag + " @N1@\n2 SOUR @S1@\n3 PAGE name page\n1 BIRT\n2 DATE 1900\n2 " + noteTag + " @N1@\n2 SOUR @S1@\n3 PAGE birth page\n3 " + noteTag + " @N2@\n3 DATA\n4 TEXT original transcript\n5 CONT second transcript line\n0 @N1@ " + noteTag + " shared note\n0 @N2@ " + noteTag + " citation note\n0 @S1@ SOUR\n1 TITL Example register\n"
			s := integrationRead(t, version, records)
			if !s.Complete {
				t.Fatalf("forward references reported incomplete: %+v", s.Diagnostics)
			}
			name := integrationLinked(t, s, "person:@I1@", "name")
			event := integrationLinked(t, s, "person:@I1@", "event")
			for _, owner := range []*collection.Record{name, event} {
				if got := integrationLinked(t, s, owner.Ref, "note"); got.Ref != "note:@N1@" || got.Note.Text != "shared note" {
					t.Errorf("%s lost shared note: %+v", owner.Ref, got)
				}
				citation := integrationLinked(t, s, owner.Ref, "citation")
				if source := integrationLinked(t, s, citation.Ref, "source"); source.Ref != "source:@S1@" {
					t.Errorf("%s cites %+v", owner.Ref, source)
				}
				if owner.Kind == "event" {
					if citation.Label != "birth page" || (len(citation.Evidence) != 1 || citation.Evidence[0].Text != "original transcript\nsecond transcript line") {
						t.Errorf("event citation lost details: %+v", citation)
					}
					if got := integrationLinked(t, s, citation.Ref, "note"); got.Ref != "note:@N2@" {
						t.Errorf("citation note attached to wrong owner: %+v", got)
					}
				} else if citation.Label != "name page" {
					t.Errorf("name citation lost page: %+v", citation)
				}
			}
			for _, link := range s.Outgoing("person:@I1@") {
				if link.Kind == "note" || link.Kind == "citation" {
					t.Errorf("nested evidence flattened onto person: %+v", link)
				}
			}
		})
	}
}

// GEDCOM 7 permits a record without an xref when nothing points to it.
func TestIntegrationGEDCOM7UnreferencedRecordsNeedNoXRef(t *testing.T) {
	s := integrationRead(t, "7.0", "0 INDI\n1 NAME Alex /Example/\n0 INDI\n1 NAME Pat /Example/\n0 SOUR\n1 TITL Unreferenced register\n")
	page, err := s.People(context.Background(), collection.PeopleOptions{Page: 1, PageSize: 10, All: true})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 {
		t.Errorf("unreferenced people were omitted: %+v", page)
	}
	sources := 0
	for _, record := range s.Records {
		if record.Kind == "source" && record.Label == "Unreferenced register" {
			sources++
		}
	}
	if sources != 1 || !s.Complete {
		t.Errorf("unreferenced source omitted or diagnosed: sources=%d diagnostics=%+v", sources, s.Diagnostics)
	}
}

func TestIntegrationCanceledReadReturnsContextError(t *testing.T) {
	path := input(t, integrationDocument("7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Read(ctx, path, collection.ReadOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read error = %v, want context.Canceled", err)
	}
}
