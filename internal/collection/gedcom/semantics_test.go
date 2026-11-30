package gedcom

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func TestGEDCOMDatePhraseWithoutPayload(t *testing.T) {
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 DATE\n3 PHRASE 5 January (year unknown)\n")
	event := integrationLinked(t, s, "person:@I1@", "event")
	if event.Date == nil || event.Date.Kind != "text" || event.Date.Text != "5 January (year unknown)" || event.Date.First != nil {
		t.Fatalf("date phrase lost or interpreted as a known date: %+v", event.Date)
	}
	if !s.Complete {
		t.Fatal(s.Diagnostics)
	}
}

func TestGEDCOMRejectsMalformedDocumentBoundaries(t *testing.T) {
	valid := integrationDocument("7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n")
	for _, document := range []string{
		strings.Replace(valid, "0 HEAD", "0 HEAD unexpected payload", 1),
		strings.Replace(valid, "0 HEAD", "0 @H1@ HEAD", 1),
		strings.Replace(valid, "0 TRLR", "0 TRLR unexpected payload", 1),
		strings.Replace(valid, "0 TRLR", "0 @T1@ TRLR", 1),
		valid + "1 NOTE ignored trailer child\n",
		strings.Replace(valid, "0 @I1@", "0 HEAD\n0 @I1@", 1),
		strings.Replace(valid, "0 @I1@", "0 TRLR\n0 @I1@", 1),
	} {
		if _, err := Read(context.Background(), input(t, document), collection.ReadOptions{}); err == nil {
			t.Fatalf("accepted malformed document boundary %q", document)
		}
	}
}

func TestGEDCOMDateAuxiliaryDetailsNeedReview(t *testing.T) {
	for _, detail := range []string{"PHRASE interpreted from baptism age", "TIME 12:30:00Z"} {
		s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 DATE 1900\n3 "+detail+"\n")
		if s.Complete || len(s.Diagnostics) == 0 {
			t.Fatalf("date detail %q silently omitted", detail)
		}
	}
}

func TestGEDCOMVoidPointersAreVersionSpecific(t *testing.T) {
	legacy := integrationRead(t, "5.5.1", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 NOTE @VOID@\n0 @VOID@ NOTE actual legacy note\n")
	if got := integrationLinked(t, legacy, "person:@I1@", "note").Note.Text; got != "actual legacy note" {
		t.Fatal(got)
	}
	modern := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 SNOTE @VOID@\n1 OBJE @VOID@\n1 SOUR @VOID@\n0 @F1@ FAM\n1 HUSB @VOID@\n1 CHIL @VOID@\n")
	if !modern.Complete || len(modern.Links) != 1 {
		t.Fatalf("null pointers became evidence: links=%+v diagnostics=%+v", modern.Links, modern.Diagnostics)
	}
}

func TestGEDCOMRejectsStructureThatSyntaxParserAccepts(t *testing.T) {
	for _, records := range []string{
		"0 @I1@ INDI\n1 BIRT\n4 DATE 1900\n",
		"0 @I1@ INDI\n0 @I1@ INDI\n",
		"0 @I1@ INDI\n1 @N1@ NOTE illegal nested identifier\n",
		"0 @VOID@ INDI\n",
	} {
		if _, err := Read(context.Background(), input(t, integrationDocument("7.0", records)), collection.ReadOptions{}); err == nil {
			t.Fatalf("accepted invalid GEDCOM structure %q", records)
		}
	}
}

func TestGEDCOMNullPointerDetailsRequireReview(t *testing.T) {
	for _, tc := range []struct{ name, records, owner string }{
		{"citation", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 SOUR @VOID@\n3 PAGE page 42\n3 NOTE qualification\n", "event"},
		{"note", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 SNOTE @VOID@\n3 _DETAIL qualification\n", "event"},
		{"media", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 OBJE @VOID@\n3 TITL qualification\n", "event"},
		{"father", "0 @F1@ FAM\n1 HUSB @VOID@\n2 PHRASE qualification\n", "family:@F1@"},
		{"mother", "0 @F1@ FAM\n1 WIFE @VOID@\n2 PHRASE qualification\n", "family:@F1@"},
		{"child", "0 @F1@ FAM\n1 CHIL @VOID@\n2 PHRASE qualification\n", "family:@F1@"},
		{"repository", "0 @S1@ SOUR\n1 TITL Example register\n1 REPO @VOID@\n2 CALN qualification\n", "source:@S1@"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := integrationRead(t, "7.0", tc.records)
			owner := tc.owner
			if owner == "event" {
				owner = integrationLinked(t, s, "person:@I1@", "event").Ref
			}
			if s.Complete || !slices.ContainsFunc(s.Diagnostics, func(d collection.Diagnostic) bool { return d.Code == "null_pointer_details" && d.Ref == owner }) {
				t.Fatalf("child-bearing null pointer was not reported on owner %s: %+v", owner, s.Diagnostics)
			}
			record, err := s.Get(owner)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(nativeText(t, s, record.Raw), "qualification") {
				t.Error("null-pointer details lost from original native subtree")
			}
			if len(s.Outgoing(owner)) != 0 {
				t.Errorf("null pointer fabricated an attachment: %+v", s.Outgoing(owner))
			}
		})
	}
}

func TestGEDCOMContinuationsBelongToTheirTextOwner(t *testing.T) {
	s := integrationRead(t, "5.5.1", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 EVEN First line\n2 TYPE Note\n2 CONT second line\n1 SOUR Inline source\n2 CONC  continued\n")
	if !s.Complete {
		t.Fatalf("text continuations reported as unsupported: %+v", s.Diagnostics)
	}
	if got := integrationLinked(t, s, "person:@I1@", "event").Event.Description; got != "First line\nsecond line" {
		t.Fatal(got)
	}
}

func TestGEDCOMRestrictionsMarkRecordsPrivate(t *testing.T) {
	for version, restriction := range map[string]string{"5.5.1": "privacy", "7.0": "CONFIDENTIAL, LOCKED"} {
		s := integrationRead(t, version, "0 @I1@ INDI\n1 NAME Alex /Example/\n1 RESN "+restriction+"\n")
		if !s.Records[0].Private {
			t.Fatalf("GEDCOM %s restriction %q imported as public", version, restriction)
		}
	}
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 RESN LOCKED\n")
	if s.Records[0].Private {
		t.Fatal("locked record imported as private")
	}
}

func TestGEDCOMCitationNotesAreLinkedNotComments(t *testing.T) {
	s := integrationRead(t, "5.5.1", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 SOUR @S1@\n2 PAGE p. 4\n2 QUAY 3\n2 NOTE @N1@\n0 @S1@ SOUR\n1 TITL Register\n0 @N1@ NOTE Shared note\n")
	citation := integrationLinked(t, s, "person:@I1@", "citation")
	if got := citation.Citation.Confidence; got == nil || *got != 4 || len(citation.Evidence) != 0 {
		t.Fatalf("QUAY 3 became %v, evidence %v", got, citation.Evidence)
	}
	if note := integrationLinked(t, s, citation.Ref, "note"); note.Note.Text != "Shared note" {
		t.Fatal(note)
	}
}

func TestGEDCOMInlineMediaKeepsEvidence(t *testing.T) {
	s := integrationRead(t, "5.5.1", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 OBJE\n2 FILE photo.jpg\n2 NOTE Photo note\n2 RESN privacy\n2 _CUSTOM value\n")
	media := integrationLinked(t, s, "person:@I1@", "media")
	if note := integrationLinked(t, s, media.Ref, "note"); note.Note.Text != "Photo note" {
		t.Fatal(note)
	}
	if !media.Private || s.Complete {
		t.Fatalf("inline media privacy or unsupported detail lost: %+v %+v", media.Raw, s.Diagnostics)
	}
}

func TestGEDCOMMultiFileMediaSharesEvidence(t *testing.T) {
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 OBJE\n2 FILE front.jpg\n2 FILE back.jpg\n2 NOTE Photo note\n2 SOUR Inline register\n3 PAGE p. 4\n")
	kinds := map[string][]string{}
	for _, record := range s.Records {
		kinds[record.Kind] = append(kinds[record.Kind], record.Ref)
	}
	if len(kinds["media"]) != 2 || len(kinds["note"]) != 1 || len(kinds["citation"]) != 1 || len(kinds["source"]) != 1 {
		t.Fatalf("multi-file evidence duplicated or lost: %v", kinds)
	}
	for _, media := range kinds["media"] {
		for _, want := range []collection.Link{{From: media, To: kinds["note"][0], Kind: "note"}, {From: media, To: kinds["citation"][0], Kind: "citation"}} {
			if !slices.ContainsFunc(s.Links, func(l collection.Link) bool { return l.From == want.From && l.To == want.To && l.Kind == want.Kind }) {
				t.Fatalf("%s lacks its %s link: %+v", media, want.Kind, s.Links)
			}
		}
	}
}

// Nested multimedia decodes each level once: records grow with the input
// lines, and links with the files linked between adjacent levels.
func TestGEDCOMNestedMediaDecodesLinearly(t *testing.T) {
	const files = 4
	nested := func(levels int) *collection.Snapshot {
		var records strings.Builder
		records.WriteString("0 @I1@ INDI\n")
		for level := 1; level <= levels; level++ {
			fmt.Fprintf(&records, "%d OBJE\n", level)
			for range files {
				fmt.Fprintf(&records, "%d FILE example.jpg\n", level+1)
			}
		}
		return integrationRead(t, "7.0", records.String())
	}
	for _, levels := range []int{5, 10} {
		s := nested(levels)
		if want := 1 + levels*files; len(s.Records) != want || len(s.Media) != levels*files {
			t.Fatalf("%d levels: got %d records, want %d", levels, len(s.Records), want)
		}
		if want := files + (levels-1)*files*files; len(s.Links) != want {
			t.Fatalf("%d levels: got %d links, want %d", levels, len(s.Links), want)
		}
	}
}

func TestGEDCOMPointersToAnotherRecordKindAreSkipped(t *testing.T) {
	s, err := Read(t.Context(), "testdata/wrong-kind-pointers.ged", collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	type link struct{ from, to, kind string }
	var links []link
	for _, l := range s.Links {
		if l.Kind != "name" && l.Kind != "event" {
			links = append(links, link{l.From, l.To, l.Kind})
		}
	}
	if want := []link{{"family:@F1@", "person:@I2@", "mother"}}; !slices.Equal(links, want) {
		t.Fatalf("mistyped pointers were linked: %+v", links)
	}
	for _, kind := range []string{"citation", "association"} {
		if slices.ContainsFunc(s.Records, func(r collection.Record) bool { return r.Kind == kind }) {
			t.Fatalf("mistyped pointer converted a %s", kind)
		}
	}
	event := integrationLinked(t, s, "person:@I1@", "event")
	var owners []string
	for _, diagnostic := range s.Diagnostics {
		if diagnostic.Code == "pointer_type" {
			owners = append(owners, diagnostic.Ref)
		}
		if diagnostic.Code == "missing_reference" {
			t.Fatalf("mistyped pointer reported as missing: %+v", diagnostic)
		}
	}
	if want := []string{"person:@I1@", event.Ref, "person:@I1@", "person:@I1@", "person:@I1@", "family:@F1@", "family:@F1@", "source:@S1@"}; s.Complete || !slices.Equal(owners, want) {
		t.Fatalf("pointer_type diagnostics: got owners %v, want %v: %+v", owners, want, s.Diagnostics)
	}
}
