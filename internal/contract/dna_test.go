package contract_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeDNAParserAndData(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	text := "Chromosome,Start,End,cM,SNPs,Side,Comment\n1,100,200,12.5,300,P,Synthetic\n"
	parsed := s.command(t, text, "dna", "parse", "--input", "@-", "--strict")
	segments := resource.List(parsed["segments"])
	if len(segments) != 1 || segments[0].Str("start") != "100" || segments[0].Str("side") != "P" {
		t.Fatal("native parsing differs", parsed)
	}
	first := s.written(t, "", "people", "create", "--given", "DNA", "--surname", "Synthetic")
	second := s.written(t, "", "people", "create", "--given", "Match", "--surname", "Synthetic")
	source := s.written(t, "", "sources", "create", "--input", `{"title":"Synthetic DNA evidence"}`)
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "synthetic sample")
	s.command(t, text, "notes", "create", "--text", "@-", "--to", "citation:"+citation.Str("handle"))
	ref := resource.Object{"ref": second.Str("handle"), "rel": "DNA", "citation_list": []any{citation.Str("handle")}}
	body, _ := resource.Encode(ref)
	s.command(t, "", "people", "edit", first.Str("handle"), "--link-add", "person_ref_list="+string(body))
	result := s.command(t, "", "dna", "matches", first.Str("gramps_id"), "--raw")
	matches := resource.List(result["matches"])
	if len(matches) != 1 || matches[0].Str("handle") != second.Str("handle") || len(resource.List(matches[0]["segments"])) != 1 || matches[0].Str("person_ref_idx") != "0" {
		t.Fatal("native match association/evidence lost", result)
	}
	raw, _, err := matches[0].ArrayField("raw_data")
	if err != nil || len(raw) != 1 || raw[0] != text {
		t.Fatal("native raw citation note lost", matches, err)
	}
	third := s.written(t, "", "people", "create", "--given", "Second", "--surname", "Synthetic")
	shared := s.command(t, text, "dna", "add-match", first.Str("gramps_id"), third.Str("gramps_id"), "--segments", "@-", "--citation", citation.Str("gramps_id"), "--dry-run")
	if notes := resource.List(shared.Obj("validation")["notes"]); len(notes) != 2 || notes[1].Str("citation") != citation.Str("gramps_id") || notes[1].Str("segments") != "1" {
		t.Fatal("a shared citation's segments were not listed", shared)
	}
	added := s.command(t, text, "dna", "add-match", first.Str("gramps_id"), third.Str("gramps_id"), "--segments", "@-", "--source", source.Str("gramps_id"), "--page", "synthetic list")
	if added["verified"] != true || added.Obj("result").Obj("validation").Str("association_index") != "1" || added.Obj("result").Obj("validation").Obj("segments").Str("segments") != "1" {
		t.Fatal("DNA match was not stored with its native parse", added)
	}
	result = s.command(t, "", "dna", "matches", first.Str("gramps_id"))
	if matches := resource.List(result["matches"]); len(matches) != 2 || matches[1].Str("person_ref_idx") != "1" || len(resource.List(matches[1]["segments"])) != 1 {
		t.Fatal("native match analysis lost the added match", result)
	}
	ydna := s.command(t, "", "dna", "ydna", first.Str("gramps_id"))
	if ydna["found"] != false || ydna["complete"] != true {
		t.Fatal("empty native Y-DNA result misrepresented", ydna)
	}
}

// TestNativeDNAParserLeniency documents the pinned parser: it accepts
// locale-formatted tables, skips rows it cannot read, reads values it cannot
// cast as 0 and fails with a 500 on rows too short for the header's required
// columns, which also breaks the person's match list. A failure here means
// upstream changed the parser; review endpoint.CheckDNAStructure,
// endpoint.AnalyzeDNA and the server-gap list.
func TestNativeDNAParserLeniency(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	german := "Chr \tB37 Start Pos'n\tB37 End Pos'n\tCentimorgans (cM)\tSNPs \tSegment threshold\n11\t69.231.796\t83.487.889\t15,5\t2.157\t210\n11\t130.347.190\t133.862.526\t1.234,56\t977\t204\n"
	parsed := s.command(t, german, "dna", "parse", "--input", "@-", "--strict")
	if segments := resource.List(parsed["segments"]); len(segments) != 2 || segments[0].Str("start") != "69231796" || segments[0].Str("cM") != "15.5" || segments[1].Str("cM") != "1234.56" {
		t.Fatal("pinned parser no longer reads German-locale numbers", parsed)
	}
	lenient := "Chromosome,Start,End,cM\n3,100,2000a,10.9\n4,100,2000,12.5\n5,100\n"
	analysis := s.command(t, lenient, "dna", "parse", "--input", "@-").Obj("analysis")
	if analysis.Str("segments") != "2" || analysis.Str("skipped") != "1" || len(resource.List(analysis["zero_values"])) != 1 {
		t.Fatal("pinned parser no longer skips unreadable rows or reads uncastable values as 0", analysis)
	}
	var output, diagnostics bytes.Buffer
	args := append(append([]string{}, s.base...), "dna", "parse", "--input", "@-", "--strict")
	if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{In: strings.NewReader(lenient), Out: &output, Err: &diagnostics}, s.env); cli.ExitCode(err) != cli.ExitUsage {
		t.Fatal("strict parse accepted skipped rows and values read as 0", err, output.String())
	}
	failing := "Name,Match,Chromosome,Start,End,cM\nSynthetic,Example,3,100,2000\n"
	body, _ := resource.Encode(resource.Object{"string": failing})
	if _, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "parsers/dna-match", Body: body}); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatal("pinned parser no longer fails on a row shorter than the header's required columns", err)
	}
	first := s.written(t, "", "people", "create", "--given", "DNA", "--surname", "Synthetic")
	second := s.written(t, "", "people", "create", "--given", "Match", "--surname", "Synthetic")
	note := s.written(t, failing, "notes", "create", "--text", "@-")
	ref, _ := resource.Encode(resource.Object{"ref": second.Str("handle"), "rel": "DNA", "note_list": []any{note.Str("handle")}})
	s.command(t, "", "people", "edit", first.Str("handle"), "--link-add", "person_ref_list="+string(ref))
	if _, err := s.client.Get(t.Context(), "people/"+first.Str("handle")+"/dna/matches", nil); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatal("pinned match list no longer fails on a note the parser fails on", err)
	}
	output.Reset()
	args = append(append([]string{}, s.base...), "dna", "parse", "--input", "@-")
	if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{In: strings.NewReader(failing), Out: &output, Err: &diagnostics}, s.env); cli.ExitCode(err) != cli.ExitUsage {
		t.Fatal("CLI sent a row the parser fails on", err, output.String())
	}
}
