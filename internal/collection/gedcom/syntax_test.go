package gedcom

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func TestSyntaxPreservesPayloadWhitespaceAndTagsInsideIdentifiers(t *testing.T) {
	for _, tc := range []struct {
		line, xref, tag, value string
		level                  int
	}{
		{"1 NOTE", "", "NOTE", "", 1},
		{"1 NOTE ", "", "NOTE", "", 1},
		{"1 NOTE    ", "", "NOTE", "   ", 1},
		{"1 NOTE  leading\tand trailing  ", "", "NOTE", " leading\tand trailing  ", 1},
		{"0 @NOTE_NOTE@ NOTE NOTE @NOTE_NOTE@ remains text", "@NOTE_NOTE@", "NOTE", "NOTE @NOTE_NOTE@ remains text", 0},
		{"0 @NAME@ INDI", "@NAME@", "INDI", "", 0},
		{"0 @N 1@ NOTE  retained", "@N 1@", "NOTE", " retained", 0},
		{"0 @I-1@ INDI", "@I-1@", "INDI", "", 0},
		{"99 _CUSTOM  retained", "", "_CUSTOM", " retained", 99},
	} {
		t.Run(tc.line, func(t *testing.T) {
			n, err := parseLine(tc.line, 17)
			if err != nil {
				t.Fatal(err)
			}
			if n.Level != tc.level || n.Line != 17 || n.XRef != tc.xref || n.Tag != tc.tag || n.Value != tc.value {
				t.Errorf("parsed line = %+v, want level %d line17 xref%q tag%q payload%q", n, tc.level, tc.xref, tc.tag, tc.value)
			}
		})
	}
}

func TestSyntaxRejectsMalformedLevelsTagsAndIdentifiers(t *testing.T) {
	for _, line := range []string{
		"", " ", "NOTE text", "1", "+1 NOTE text", "-1 NOTE text", "00 NOTE text", "100 NOTE text", "1x NOTE text",
		"1\tNOTE text", "1 _ value", "1 2NAME value", "1 NO@TE value",
		"0 @I1 INDI", "0 @@ INDI", "0 @@I1@@ INDI", "0 @-I1@ INDI", "0 @I1@", "0 @I1@INDI",
	} {
		t.Run(line, func(t *testing.T) {
			if _, err := parseLine(line, 23); err == nil || !strings.Contains(err.Error(), "line 23") {
				t.Errorf("malformed input %q did not produce line-specific error: %v", line, err)
			}
		})
	}
}

func TestSyntaxLegacyStructuralSpacingPreservesPayload(t *testing.T) {
	records := "0  @I1@   INDI\n1  NAME Alex /Example/\n1   NOTE   first  \n2  CONT    \n2 CONT   next  \n0  _PUBLISH\n"
	s := integrationRead(t, "5.5.1", records)
	note := integrationLinked(t, s, "person:@I1@", "note")
	if got, want := note.Note.Text, "  first  \n   \n  next  "; got != want {
		t.Errorf("payload whitespace changed: got%q want%q", got, want)
	}
	spacingDiagnostics := 0
	for _, diagnostic := range s.Diagnostics {
		if diagnostic.Code == "nonstandard_spacing" {
			spacingDiagnostics++
		}
	}
	if s.Complete || spacingDiagnostics == 0 {
		t.Errorf("nonstandard spacing accepted without review: complete=%v diagnostics=%+v", s.Complete, s.Diagnostics)
	}
	if text, _ := collection.GEDCOMText(s.Tables, collection.GEDCOMRange{FirstLine: 1, LastLine: strings.Count(integrationDocument("5.5.1", records), "\n")}); !strings.Contains(text, "\n0  _PUBLISH\n") {
		t.Error("original nonstandard line was not retained")
	}
}

func TestSyntaxGEDCOM7RejectsExtraStructuralSpaces(t *testing.T) {
	for _, records := range []string{
		"0  @I1@ INDI\n1 NAME Alex /Example/\n",
		"0 @I1@  INDI\n1 NAME Alex /Example/\n",
		"0 @I1@ INDI\n1  NAME Alex /Example/\n",
		"0  _PUBLISH\n",
	} {
		if _, err := Read(context.Background(), input(t, integrationDocument("7.0", records)), collection.ReadOptions{}); err == nil || !strings.Contains(err.Error(), "structural spacing") {
			t.Errorf("GEDCOM 7 structural spacing %q not rejected: %v", records, err)
		}
	}
}

func TestSyntaxPointersConsumeTheWholeValue(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"@I1@", true}, {"@missing@", true}, {"@NAME_NOTE_1@", true}, {"@VOID@", true},
		{"@@I1@@", false}, {"@@I1@", false}, {"@I1@ text", false}, {" @I1@", false}, {"@I1@ ", false}, {"@I 1@", false}, {"@@", false},
	} {
		if got := isXRef(tc.value, 7); got != tc.want {
			t.Errorf("xref %q = %v, want %v", tc.value, got, tc.want)
		}
	}
	for _, tc := range []struct{ value, want string }{{"@@I1@", "@I1@"}, {"@@@", "@@"}, {"interior @@", "interior @@"}, {" @@leading space", " @@leading space"}} {
		if got := unescapeLeadingAt(tc.value); got != tc.want {
			t.Errorf("GEDCOM 7 unescape %q = %q, want %q", tc.value, got, tc.want)
		}
	}
}

func TestSyntaxLegacyXRefsResolvePunctuationSpacesAndUnicode(t *testing.T) {
	for _, id := range []string{"I-1", "I.1", "I 1", "I!1", "Ié1"} {
		t.Run(id, func(t *testing.T) {
			xref := "@" + id + "@"
			s := integrationRead(t, "5.5.1", "0 "+xref+" INDI\n1 NAME Alex /Example/\n1 NOTE @N 1@\n0 @F.1@ FAM\n1 HUSB "+xref+"\n0 @N 1@ NOTE Shared legacy note\n")
			person, err := s.Get("person:" + xref)
			if err != nil {
				t.Fatal(err)
			}
			if got := integrationLinked(t, s, "family:@F.1@", "father"); got.Ref != person.Ref {
				t.Errorf("legacy family pointer changed: %+v", got)
			}
			if got := integrationLinked(t, s, person.Ref, "note"); got.Ref != "note:@N 1@" || got.Note.Text != "Shared legacy note" {
				t.Errorf("legacy note pointer changed: %+v", got)
			}
			if !s.Complete {
				t.Fatal(s.Diagnostics)
			}
		})
	}
}

func TestSyntaxGEDCOM7RejectsLegacyIdentifierCharacters(t *testing.T) {
	for _, id := range []string{"I-1", "I.1", "I 1", "I!1", "Ié1"} {
		for _, records := range []string{"0 @" + id + "@ INDI\n1 NAME Alex /Example/\n", "0 @F1@ FAM\n1 HUSB @" + id + "@\n"} {
			if _, err := Read(context.Background(), input(t, integrationDocument("7.0", records)), collection.ReadOptions{}); err == nil {
				t.Errorf("GEDCOM 7 accepted legacy declaration or pointer %q", records)
			}
		}
	}
	for _, value := range []string{"@-I1@", "@I\t1@", "@I\x7f1@", "@@I1@@"} {
		if isXRef(value, 5) {
			t.Errorf("legacy pointer accepted malformed value %q", value)
		}
	}
}

func TestSyntaxReadPreservesWhitespaceOnlyContinuationsAndPhysicalLines(t *testing.T) {
	for _, ending := range []string{"\n", "\r", "\r\n"} {
		t.Run(strings.ReplaceAll(strings.ReplaceAll(ending, "\r", "CR"), "\n", "LF"), func(t *testing.T) {
			lines := []string{"0 HEAD", "1 GEDC", "2 VERS 7.0", "", "0 @NAME@ INDI", "1 NAME Alex /Example/", "1 NOTE  ", "2 CONT    ", "2 CONT", "2 CONT  trailing  ", "0 TRLR", ""}
			s, err := Read(context.Background(), input(t, "\ufeff"+strings.Join(lines, ending)), collection.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			person, err := s.Get("person:@NAME@")
			if err != nil {
				t.Fatal(err)
			}
			var native collection.GEDCOMRange
			if err := json.Unmarshal([]byte(person.Raw.String("GEDCOM")), &native); err != nil {
				t.Fatal(err)
			}
			if native.FirstLine != 5 || native.LastLine != 10 {
				t.Errorf("physical line numbers lost: %+v", native)
			}
			note := integrationLinked(t, s, person.Ref, "note")
			if got, want := note.Note.Text, " \n   \n\n trailing  "; got != want {
				t.Errorf("whitespace-only continuation changed: got%q want%q", got, want)
			}
		})
	}
}
