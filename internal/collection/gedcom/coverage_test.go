package gedcom

import (
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func TestUnconvertedPathsAreDiagnosedBelowHandledTags(t *testing.T) {
	for _, tc := range []struct {
		name, records string
		paths         []string
	}{
		{"scalar details", "0 @I1@ INDI\n1 SEX F\n2 _DETAIL qualification\n", []string{"INDI.SEX._DETAIL"}},
		{"event type", "0 @I1@ INDI\n1 BIRT\n2 TYPE civil registration\n", []string{"INDI.BIRT.TYPE"}},
		{"place form", "0 @I1@ INDI\n1 BIRT\n2 PLAC Example town\n3 FORM Town, County, Country\n", []string{"INDI.BIRT.PLAC.FORM"}},
		{"citation details", "0 @I1@ INDI\n1 SOUR @S1@\n2 EVEN BIRT\n3 ROLE witness\n0 @S1@ SOUR\n1 TITL Register\n", []string{"INDI.SOUR.EVEN", "INDI.SOUR.EVEN.ROLE"}},
		{"citation time", "0 @I1@ INDI\n1 SOUR @S1@\n2 DATA\n3 DATE 1900\n4 TIME 12:00\n0 @S1@ SOUR\n1 TITL Register\n", []string{"INDI.SOUR.DATA.DATE.TIME"}},
		{"name type details", "0 @I1@ INDI\n1 NAME Alex /Example/\n2 TYPE birth\n3 _DETAIL qualification\n", []string{"INDI.NAME.TYPE._DETAIL"}},
		{"continuation details", "0 @I1@ INDI\n1 NOTE First\n2 CONT Second\n3 _DETAIL qualification\n", []string{"INDI.NOTE.CONT._DETAIL"}},
		{"unmatched child family", "0 @I1@ INDI\n1 FAMC @F1@\n2 PEDI adopted\n0 @F1@ FAM\n", []string{"INDI.FAMC", "INDI.FAMC.PEDI"}},
		{"unmatched spouse family", "0 @I1@ INDI\n1 FAMS @F1@\n0 @F1@ FAM\n", []string{"INDI.FAMS"}},
		{"unknown subtree", "0 @I1@ INDI\n1 _CUSTOM opaque\n2 BIRT\n3 DATE 1900\n", []string{"INDI._CUSTOM", "INDI._CUSTOM.BIRT", "INDI._CUSTOM.BIRT.DATE"}},
		{"partial restriction", "0 @I1@ INDI\n1 RESN\n2 CONC LOCKED\n", []string{"INDI.RESN"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := integrationRead(t, "7.0", tc.records)
			if s.Complete {
				t.Fatal("unconverted data reported complete")
			}
			for _, path := range tc.paths {
				if !slices.ContainsFunc(s.Diagnostics, func(d collection.Diagnostic) bool { return strings.Contains(d.Message, "GEDCOM "+path+" on line ") }) {
					t.Errorf("missing diagnostic for %s: %+v", path, s.Diagnostics)
				}
			}
		})
	}
}

func TestDuplicateScalarIsNotSilentlyMarkedConverted(t *testing.T) {
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 BIRT\n2 DATE 1900\n2 DATE 1901\n")
	if s.Complete || len(s.Diagnostics) != 1 || !strings.Contains(s.Diagnostics[0].Message, "INDI.BIRT.DATE on line 7") {
		t.Fatalf("ignored duplicate date was not diagnosed: %+v", s.Diagnostics)
	}
}

func TestChildQualifiersAndMatchedFamilyReferencesAreConverted(t *testing.T) {
	for _, location := range []string{"child", "person"} {
		t.Run(location, func(t *testing.T) {
			personDetails, childDetails := "", ""
			if location == "child" {
				childDetails = "2 _FREL Adopted\n2 _MREL Foster\n"
			} else {
				personDetails = "2 _FREL Adopted\n2 _MREL Foster\n"
			}
			s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 FAMC @F1@\n"+personDetails+"0 @I2@ INDI\n1 FAMS @F1@\n0 @F1@ FAM\n1 HUSB @I2@\n1 CHIL @I1@\n"+childDetails)
			if !s.Complete {
				t.Fatal(s.Diagnostics)
			}
			if child := integrationLinked(t, s, "family:@F1@", "child"); child.Ref != "person:@I1@" {
				t.Fatal("child link targets the wrong person", child)
			}
			for _, link := range s.Outgoing("family:@F1@") {
				if link.Kind == "child" && (link.Child.Father.Type != "Adopted" || link.Child.Mother.Type != "Foster") {
					t.Fatal("directional relationships became birth", link.Child)
				}
			}
		})
	}
}

func TestConflictingChildQualifiersRequireReview(t *testing.T) {
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 FAMC @F1@\n2 PEDI adopted\n0 @F1@ FAM\n1 CHIL @I1@\n2 _FREL Birth\n")
	if s.Complete || !slices.ContainsFunc(s.Diagnostics, func(d collection.Diagnostic) bool { return d.Code == "parentage_conflict" }) {
		t.Fatal("conflicting parentage did not require review", s.Diagnostics)
	}
	if child := integrationLinked(t, s, "family:@F1@", "child"); child.Ref != "person:@I1@" {
		t.Fatal("child link targets the wrong person", child)
	}
	for _, link := range s.Outgoing("family:@F1@") {
		if link.Kind == "child" && (link.Child.Father.Type != "Unknown" || link.Child.Mother.Type != "Adopted") {
			t.Fatal("conflicting relationship was silently chosen", link.Child)
		}
	}
}

func TestNameTypeAndCitationDateAreConverted(t *testing.T) {
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n2 TYPE married\n1 SOUR @S1@\n2 DATA\n3 DATE ABT 1900\n3 TEXT Transcript\n0 @S1@ SOUR\n1 TITL Register\n")
	if !s.Complete {
		t.Fatal(s.Diagnostics)
	}
	name := integrationLinked(t, s, "person:@I1@", "name")
	if name.Name.Type != "Married Name" {
		t.Fatal("name type lost", name.Name)
	}
	citation := integrationLinked(t, s, "person:@I1@", "citation")
	if citation.Date == nil || citation.Date.First == nil || *citation.Date.First.Year != 1900 || citation.Date.Modifier != "ABT" || (len(citation.Evidence) != 1 || citation.Evidence[0] != collection.EvidenceText{Label: "ActualText", Text: "Transcript"}) {
		t.Fatal("citation date or transcript lost", citation)
	}
}
