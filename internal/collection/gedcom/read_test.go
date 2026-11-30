package gedcom

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

const fixture = `0 HEAD
1 GEDC
2 VERS 5.5.1
1 CHAR UTF-8
0 @I1@ INDI
1 NAME Alice /Example/
2 NOTE Name spelling from register
2 SOUR @S1@
3 PAGE 42
1 SEX F
1 BIRT
2 DATE ABT 1 JAN 1880
2 PLAC Example town
2 SOUR @S1@
3 PAGE 42
3 DATA
4 TEXT Original transcript
5 CONT Second line
3 OBJE @M1@
1 FAMC @F1@
2 PEDI adopted
0 @I2@ INDI
1 NAME Pat /Example/
1 SEX M
1 FAMS @F1@
0 @I3@ INDI
1 NAME Jo /Example/
1 SEX F
1 FAMS @F1@
0 @F1@ FAM
1 HUSB @I2@
1 WIFE @I3@
1 CHIL @I1@
1 MARR
2 DATE BET 1878 AND 1879
0 @S1@ SOUR
1 TITL Example register
1 AUTH Archive
1 PUBL Collection
1 REPO @R1@
2 CALN book 8
3 MEDI Book
0 @R1@ REPO
1 NAME Example archive
0 @M1@ OBJE
1 FILE scans/page.txt
2 TITL Register scan
0 TRLR
`

func input(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "branch.ged")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func nativeText(t *testing.T, s *collection.Snapshot, row collection.Row) string {
	t.Helper()
	var span collection.GEDCOMRange
	if err := json.Unmarshal([]byte(row.String("GEDCOM")), &span); err != nil || span.FirstLine < 1 || span.LastLine < span.FirstLine {
		t.Fatalf("invalid native line range: %s (%v)", row.String("GEDCOM"), err)
	}
	text, ok := collection.GEDCOMText(s.Tables, span)
	if !ok {
		t.Fatalf("native range %+v is not fully retained", span)
	}
	return text
}
func TestGEDCOMSameSelectionModelPreservesCitationMediaAndNameNotes(t *testing.T) {
	root := t.TempDir()
	testcheck.Require(t).Error(os.Mkdir(filepath.Join(root, "scans"), 0700))
	testcheck.Require(t).Error(os.WriteFile(filepath.Join(root, "scans", "page.txt"), []byte("original scan"), 0600))
	s, err := Read(context.Background(), input(t, fixture), collection.ReadOptions{MediaRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	if !s.Complete {
		t.Fatal(s.Diagnostics)
	}
	b, err := s.Extract(context.Background(), collection.Selection{People: []string{"person:@I1@"}, Ancestors: 1, MaxPeople: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Selected) != 3 || !b.Complete || len(b.Media) != 1 || b.Media[0].SHA256 == "" {
		t.Fatal(b.Summary())
	}
	citationOwners := 0
	for _, l := range b.Links {
		if l.Kind == "media" {
			r, _ := s.Get(l.From)
			if r.Kind != "citation" {
				t.Fatal("media ownership flattened")
			}
			citationOwners++
		}
		if l.Kind == "child" && l.Child.Mother.Type != "Adopted" {
			t.Fatal("parentage lost")
		}
	}
	if citationOwners != 1 {
		t.Fatal("citation scan missing")
	}
}
func TestGEDCOMRejectsMalformedReferencesLevelsAndEncoding(t *testing.T) {
	cases := []string{"0 HEAD\n1 GEDC\n2 VERS 5.5.1\n1 CHAR IBMPC\n0 TRLR", "0 HEAD\n2 GEDC\n0 TRLR", "0 HEAD\n1 GEDC\n2 VERS 5.5.1\n0 @I1@ INDI\n0 @I1@ INDI\n0 TRLR", "0 HEAD\n1 GEDC\n2 VERS 5.4\n0 TRLR"}
	for _, text := range cases {
		if _, err := Read(context.Background(), input(t, text), collection.ReadOptions{}); err == nil {
			t.Fatalf("accepted malformed input %q", text)
		}
	}
	s, err := Read(context.Background(), input(t, "0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @F1@ FAM\n1 HUSB @missing@\n0 TRLR\n"), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Complete || len(s.Diagnostics) == 0 {
		t.Fatal("missing pointer silently accepted")
	}
}
func TestGEDCOMExtensionsRemainRawWithSelectedDiagnostics(t *testing.T) {
	text := "0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @I1@ INDI\n1 NAME Éva /Example/\n1 _CUSTOM opaque value\n2 _CHILD retained too\n0 TRLR\n"
	s, err := Read(context.Background(), input(t, text), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Get("person:@I1@")
	if err != nil {
		t.Fatal(err)
	}
	if p.Raw.String("GEDCOM") == "" || s.Complete || len(s.Diagnostics) != 2 || s.Diagnostics[0].Ref != p.Ref || s.Diagnostics[1].Ref != p.Ref {
		t.Fatal("extension silently discarded", s.Diagnostics)
	}
}

func TestReadFamilySearchGEDCOMIdentity(t *testing.T) {
	for _, id := range []string{"test-123", "invalid"} {
		file := input(t, "0 HEAD\n1 GEDC\n2 VERS 5.5.1\n1 CHAR UTF-8\n0 @I1@ INDI\n1 NAME Alice /Example/\n1 _FSFTID "+id+"\n0 TRLR\n")
		s, err := Read(context.Background(), file, collection.ReadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		person, _ := s.Get("person:@I1@")
		if id == "invalid" {
			if s.Complete || len(person.Identities) != 0 {
				t.Fatal("invalid PID accepted")
			}
		} else if len(person.Identities) != 1 || person.Identities[0].ID != "TEST-123" {
			t.Fatal("PID not interpreted", person)
		}
	}
}
