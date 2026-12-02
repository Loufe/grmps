package endpoint

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestDNAMatchEvidencePrecisionBoundsAndStaleAssociationChecks(t *testing.T) {
	badIndex := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/people/one":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"one","gramps_id":"I1","person_ref_list":[{"ref":"two","rel":"DNA"},{"ref":"three","rel":"DNA"}]}`))
		case "/api/people/one/dna/matches":
			if r.URL.Query().Get("raw") != "true" {
				t.Error("raw option lost")
			}
			idx := 0
			if badIndex {
				idx = 4
			}
			testcheck.Check(t).Result(fmt.Fprintf(w, `[{"handle":"two","person_ref_idx":%d,"segments":[{"start":9223372036854775807,"stop":9223372036854775807,"unknown":true}],"note_handles":["note"],"raw_data":["exact\n"]},{"handle":"three","person_ref_idx":1,"segments":[]}]`, idx))
		case "/api/people/one/ydna":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"tree_version":"synthetic-v1","clade_lineage":[{"name":"Synthetic","unknown":{"value":9223372036854775807}}],"raw_data":"synthetic raw"}`))
		default:
			t.Error("unexpected DNA request", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "opaque"}}})
	result, _, err := DNAData(t.Context(), client, "handle:one", "matches", DNAOptions{IncludeRaw: true, Limit: 1})
	if err != nil || result.Complete || result.Total == nil || *result.Total != 2 {
		t.Fatal("bound metadata lost", result, err)
	}
	segment := resource.List(result.Matches[0]["segments"])[0]
	if segment.Str("start") != "9223372036854775807" || segment["unknown"] != true {
		t.Fatal("exact native segment metadata lost", segment)
	}
	badIndex = true
	result, _, err = DNAData(t.Context(), client, "handle:one", "matches", DNAOptions{IncludeRaw: true})
	var domain *fault.Error
	if result.Person != nil || !errors.As(err, &domain) || domain.Code != fault.ConflictCode {
		t.Fatal("disagreeing association index was not a conflict", err)
	}
	badIndex = false
	result, _, err = DNAData(t.Context(), client, "handle:one", "ydna", DNAOptions{IncludeRaw: true})
	if err != nil || result.Result.Str("tree_version") != "synthetic-v1" {
		t.Fatal("Y-DNA native fields lost", result, err)
	}
}

func TestDNAStructureRefusesOnlyRowsTheServerFailsOnOrShifts(t *testing.T) {
	// A MyHeritage-style header places centimorgans in column 8.
	text := "\r\nName,Match Name,Chromosome,Start Location,End Location,Start RSID,End RSID,Centimorgans,SNPs\r\n" +
		"Synthetic,Example,10,100,2000,rs1,rs2,27.7,300\r\n" +
		"Synthetic,Example,10,100,2000,rs1\r\n" +
		"\r\n" +
		"Synthetic,Example,10,100,2000,rs1,rs2,27.7,300,Extra, value\r\n" +
		"10,100\r\n"
	s := CheckDNAStructure(text)
	if s.Delimiter != "," || len(s.Header) != 9 || s.Rows != 4 {
		t.Fatal("native table structure misread", s)
	}
	if len(s.Failing) != 1 || s.Failing[0].Row != 4 || len(s.Shifted) != 1 || s.Shifted[0].Row != 6 {
		t.Fatal("failing or shifted rows misidentified", s)
	}
	if err := s.Err(); err == nil || !strings.Contains(err.Error(), "1 DNA segment rows rejected") {
		t.Fatal("a row the server fails on was not refused", err)
	}
	// The server's reference Gramplet table: shorter rows are read on purpose.
	gramplet := CheckDNAStructure("Chromosome,Start Location,End Location,Centimorgans,Matching SNPs,Name,Match Name\n3,56950055,64247327,10.9,375,Synthetic, Example\n11,25878681,35508918,9.9,396\n")
	if gramplet.Err() != nil || len(gramplet.Shifted) != 0 || gramplet.Rows != 2 {
		t.Fatal("rows shorter than the header were flagged", gramplet)
	}
	for _, text := range []string{"1,100,200,12.5,300,P,first,extra\n2,100\n", "Name,Match,Notes,Other\n1,2,3,4\n", "1 100 200 12.5\n", ""} {
		if s := CheckDNAStructure(text); s.Err() != nil || len(s.Shifted) != 0 {
			t.Fatal("a headerless, unreadable or empty table was flagged", text, s)
		}
	}
}

func TestDNAAnalysisAcceptsGEDmatchGermanLocale(t *testing.T) {
	text := "Chr \tB37 Start Pos'n\tB37 End Pos'n\tCentimorgans (cM)\tSNPs \tSegment threshold\tBunch limit\tSNP Density Ratio\n" +
		"11\t69.231.796\t83.487.889\t15,5\t2.157\t210\t126\t0,29\n" +
		"11\t130.347.190\t133.862.526\t11,1\t977\t204\t122\t0,34"
	s := CheckDNAStructure(text)
	if s.Delimiter != "\t" || s.Rows != 2 || s.Err() != nil {
		t.Fatal("German-locale GEDmatch table refused", s)
	}
	// The segments the pinned server parses from it (tests/test_dna_match_parser.py:116-140).
	native := []resource.Object{
		{"chromosome": "11", "start": json.Number("69231796"), "stop": json.Number("83487889"), "side": "U", "cM": json.Number("15.5"), "SNPs": json.Number("2157"), "comment": "210"},
		{"chromosome": "11", "start": json.Number("130347190"), "stop": json.Number("133862526"), "side": "U", "cM": json.Number("11.1"), "SNPs": json.Number("977"), "comment": "204"},
	}
	if a := AnalyzeDNA(s, native); a.Err() != nil || a.Segments != 2 || a.Skipped != 0 {
		t.Fatal("German-locale GEDmatch parse reported findings", a, a.Err())
	}
}

func TestDNAAnalysisReportsSkippedRowsAndValuesReadAsZero(t *testing.T) {
	s := CheckDNAStructure("Chromosome,Start,End,cM\n3,100,2000a,10.9\n4,100,2000,12.5\n5,100\n")
	native := []resource.Object{
		{"chromosome": "3", "start": json.Number("100"), "stop": json.Number("0"), "cM": json.Number("10.9")},
		{"chromosome": "4", "start": json.Number("100"), "stop": json.Number("2000"), "cM": json.Number("0.0")},
	}
	a := AnalyzeDNA(s, native)
	if a.Rows != 3 || a.Segments != 2 || a.Skipped != 1 || len(a.Zero) != 2 || a.Zero[0].Fields[0] != "stop" || a.Zero[1].Fields[0] != "cM" {
		t.Fatal("skipped rows or values read as 0 were not reported", a)
	}
	err := a.Err()
	var domain *fault.Error
	if !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode || !strings.Contains(err.Error(), "skips 1 of 3 rows") || !strings.Contains(err.Error(), "2 segments have") {
		t.Fatal("strict analysis did not fail on its findings", err)
	}
	if AnalyzeDNA(CheckDNAStructure("1 100 200 5"), nil).Err() == nil {
		t.Fatal("a table without segments passed a strict check")
	}
}

func TestYDNAValidationRejectsItemsYcladeIgnores(t *testing.T) {
	v := ValidateYDNA(" M269+, L21+ ,U106-\n")
	if v.Value != "M269+, L21+ ,U106-" || len(v.SNPs) != 3 || v.SNPs[2] != (YDNASNP{SNP: "U106", Result: "-"}) || v.Err() != nil {
		t.Fatal("valid SNP list misread", v)
	}
	v = ValidateYDNA("M269+, L21, , Z 1+, M269-, P312?")
	if len(v.SNPs) != 1 || len(v.Rejected) != 5 || v.Rejected[3].Reason != "SNP M269 repeats item 1" || v.Err() == nil {
		t.Fatal("ignored SNP items were not rejected", v)
	}
	if ValidateYDNA(" ").Err() == nil {
		t.Fatal("empty SNP list accepted")
	}
}
