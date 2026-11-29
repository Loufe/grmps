package write

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

// dnaRuntime serves native DNA parsing and Y-DNA analysis from the fake's
// records; parse stands in for the native parser.
func dnaRuntime(t *testing.T, fake *grampsfake.Server, parse func(*testing.T, string) []resource.Object) Runtime {
	reply := func(w http.ResponseWriter, value any) {
		w.Header().Set("Content-Type", "application/json")
		testcheck.Check(t).Error(json.NewEncoder(w).Encode(value))
	}
	fake.Override("POST /api/parsers/dna-match", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		var body struct {
			String string `json:"string"`
		}
		testcheck.Check(t).Error(json.NewDecoder(r.Body).Decode(&body))
		reply(w, parse(t, body.String))
	})
	fake.Override("GET /api/people/{handle}/ydna", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		value := resource.AttributeValue(fake.Record(resource.People, r.PathValue("handle")), "Y-DNA")
		if value == "" {
			reply(w, resource.Object{})
			return
		}
		reply(w, resource.Object{"clade_lineage": []any{map[string]any{"name": "R-Synthetic"}}, "tree_version": "synthetic", "raw_data": value})
	})
	return NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
}

// nativeParse stands in for the native parser on comma tables whose header,
// when present, starts with Chr: each row of four or more values is a segment.
func nativeParse(_ *testing.T, text string) []resource.Object {
	out := []resource.Object{}
	for _, row := range strings.Split(strings.TrimSpace(text), "\n") {
		fields := strings.Split(row, ",")
		if len(fields) < 4 || strings.HasPrefix(fields[0], "Chr") {
			continue
		}
		out = append(out, resource.Object{"chromosome": fields[0], "start": json.Number(fields[1]), "stop": json.Number(fields[2]), "side": "U", "cM": json.Number(fields[3]), "SNPs": json.Number("0"), "comment": ""})
	}
	return out
}

func dnaFixture(t *testing.T) *grampsfake.Server {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "people", `{"handle":"tested","gramps_id":"I1","primary_name":{"first_name":"Tested"},"person_ref_list":[{"_class":"PersonRef","ref":"other","rel":"Godfather","private":true,"citation_list":[],"note_list":[]}],"attribute_list":[{"_class":"Attribute","type":"Occupation","value":"Synthetic","private":false,"citation_list":[],"note_list":[]}],"future":{"exact":9007199254740993}}`)
	fake.SeedJSON(t, "people", `{"handle":"match","gramps_id":"I2","primary_name":{"first_name":"Match"}}`)
	fake.SeedJSON(t, "people", `{"handle":"other","gramps_id":"I3","primary_name":{"first_name":"Other"}}`)
	fake.SeedJSON(t, "sources", `{"handle":"source","gramps_id":"S1","title":"Synthetic DNA results"}`)
	return fake
}

func TestDNAMatchWorkflowStoresCitedEvidenceAndReportsNativeParse(t *testing.T) {
	fake := dnaFixture(t)
	runtime := dnaRuntime(t, fake, nativeParse)
	table := "Chromosome,Start,End,cM,SNPs,Side,Comment\n1,100,2000,12.5,300,,first\n2,500,9000,7,120,M,second\n"
	options := DNAMatchOptions{Action: "add", Person: "I1", Match: "I2", AssociationIndex: -1, Segments: &table, Provenance: DNAProvenance{Source: "S1", Page: "Synthetic match list"}, DryRun: true}
	preview, err := runtime.DNAMatch(t.Context(), options)
	if err != nil {
		t.Fatal(err)
	}
	report := preview.Validation.(DNAMatchReport)
	if report.AssociationIndex != 1 || report.Segments.Segments != 2 || len(report.Notes) != 1 || report.Notes[0].Segments != 2 || !strings.HasPrefix(report.Notes[0].Handle, "created:") || len(preview.Preview.(StepsPreview).Steps) != 3 {
		t.Fatal("preview lacks the native parse, read notes or planned evidence", preview)
	}
	options.DryRun, options.Expect = false, preview.Preview.(StepsPreview).ReviewHash
	result, err := runtime.DNAMatch(t.Context(), options)
	if err != nil || !result.Outcome.Verified || result.Native != nil {
		t.Fatal("reviewed DNA match was not written", result, err)
	}
	person := fake.Record(resource.People, "tested")
	refs := resource.List(person["person_ref_list"])
	if len(refs) != 2 || refs[0]["private"] != true || refs[1].Str("ref") != "match" || refs[1].Str("rel") != "DNA" || person.Obj("future").Str("exact") != "9007199254740993" {
		t.Fatal("association or unrelated person data lost", person)
	}
	note := assertDNAMatchEvidence(t, fake, refs[1], table)

	again := options
	again.Expect = ""
	if _, err := runtime.DNAMatch(t.Context(), again); err == nil || !strings.Contains(err.Error(), "edit-match") {
		t.Fatal("an existing association was reused without selection", err)
	}

	replacement := "1,100,2000,13,300\n"
	edit := DNAMatchOptions{Action: "edit", Person: "I1", Match: "I2", AssociationIndex: -1, Segments: &replacement}
	if err := edit.Validate(); err == nil {
		t.Fatal("note reuse was accepted without explicit selection")
	}
	edit.Note = note.Str("gramps_id")
	if result, err = runtime.DNAMatch(t.Context(), edit); err != nil || !result.Outcome.Verified || result.Validation.(DNAMatchReport).Segments.Segments != 1 {
		t.Fatal("segment edit failed", result, err)
	}
	if fake.Record(resource.Notes, note.Str("handle")).Obj("text").Str("string") != replacement {
		t.Fatal("segment text was not replaced")
	}

	remove := DNAMatchOptions{Action: "remove", Person: "I1", Match: "I2", AssociationIndex: -1}
	if result, err = runtime.DNAMatch(t.Context(), remove); err != nil || result.Validation.(DNAMatchReport).AssociationIndex != -1 {
		t.Fatal("association removal failed", result, err)
	}
	refs = resource.List(fake.Record(resource.People, "tested")["person_ref_list"])
	if len(refs) != 1 || refs[0].Str("rel") != "Godfather" || fake.Record(resource.Notes, note.Str("handle")) == nil {
		t.Fatal("removal changed unrelated associations or deleted evidence", refs)
	}
}

func TestDNAMatchListsSharedCitationNotesAndRefusesUnreadableTables(t *testing.T) {
	fake := dnaFixture(t)
	fake.SeedJSON(t, "notes", `{"handle":"extra","gramps_id":"N9","text":{"string":"3,100,2000,5"}}`)
	fake.SeedJSON(t, "citations", `{"handle":"cited","gramps_id":"C1","source_handle":"source","note_list":["extra"],"attribute_list":[]}`)
	fake.SeedJSON(t, "notes", `{"handle":"broken","gramps_id":"N10","text":{"string":"Name,Match,Chromosome,Start,End,cM\nSynthetic,Example,3,100,2000\nSynthetic,Example,3,100,2000,5"}}`)
	fake.SeedJSON(t, "citations", `{"handle":"failing","gramps_id":"C2","source_handle":"source","note_list":["broken"],"attribute_list":[]}`)
	table := "1,100,2000,12.5,300\n2,500,9000,7,120\n"
	options := DNAMatchOptions{Action: "add", Person: "I1", Match: "I2", AssociationIndex: -1, Segments: &table, Provenance: DNAProvenance{Citation: "C1"}, DryRun: true}
	preview, err := dnaRuntime(t, fake, nativeParse).DNAMatch(t.Context(), options)
	notes := preview.Validation.(DNAMatchReport).Notes
	if err != nil || len(notes) != 2 || notes[0].Segments != 2 || notes[1] != (DNAMatchNote{Handle: "extra", GrampsID: "N9", Citation: "C1", Segments: 1}) {
		t.Fatal("segments a shared citation adds to the match were not listed", notes, err)
	}
	options.DryRun, options.Provenance.Citation = false, "C2"
	if _, err := dnaRuntime(t, fake, nativeParse).DNAMatch(t.Context(), options); err == nil || !strings.Contains(err.Error(), "note N10 read by the DNA association") {
		t.Fatal("a cited note the server fails on was accepted", err)
	}
	options.Provenance.Citation = "C1"
	empty := dnaRuntime(t, fake, func(*testing.T, string) []resource.Object { return []resource.Object{} })
	if _, err := empty.DNAMatch(t.Context(), options); err == nil || !strings.Contains(err.Error(), "reads no DNA segments") {
		t.Fatal("a table without native segments was accepted", err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" && request.Path != "/api/parsers/dna-match" {
			t.Fatal("refused DNA match sent a write", request)
		}
	}
	failing := "Name,Match,Chromosome,Start,End,cM\nSynthetic,Example,3,100,2000\n"
	options.Segments = &failing
	if err := options.Validate(); err == nil || !strings.Contains(err.Error(), "Gramps Web fails on shorter rows") {
		t.Fatal("a row the server fails on was not refused before any request", err)
	}
}

func TestDNAMatchSegmentEditRequiresACitation(t *testing.T) {
	fake := dnaFixture(t)
	fake.SeedJSON(t, "notes", `{"handle":"segments","gramps_id":"N1","type":"Association Note","text":{"string":"1,100,2000,5"}}`)
	fake.SeedJSON(t, "people", `{"handle":"uncited","gramps_id":"I4","primary_name":{"first_name":"Uncited"},"person_ref_list":[{"_class":"PersonRef","ref":"match","rel":"DNA","private":false,"citation_list":[],"note_list":["segments"]}]}`)
	replacement := "1,100,2000,6\n"
	edit := DNAMatchOptions{Action: "edit", Person: "I4", Match: "I2", AssociationIndex: -1, Note: "N1", Segments: &replacement}
	if _, err := dnaRuntime(t, fake, nativeParse).DNAMatch(t.Context(), edit); err == nil || !strings.Contains(err.Error(), "cites no citation") {
		t.Fatal("segments were replaced on an uncited association", err)
	}
	edit.Provenance.Source = "S1"
	if result, err := dnaRuntime(t, fake, nativeParse).DNAMatch(t.Context(), edit); err != nil || !result.Outcome.Verified {
		t.Fatal("cited segment edit failed", result, err)
	}
}

func TestYDNAWorkflowRequiresSelectionAndReportsNativeValue(t *testing.T) {
	fake := dnaFixture(t)
	runtime := dnaRuntime(t, fake, nativeParse)
	options := YDNAOptions{Person: "I1", SNPs: "M269+, L21+\n", AttributeIndex: -1, Provenance: DNAProvenance{Source: "S1"}}
	result, err := runtime.YDNA(t.Context(), options)
	if err != nil || !result.Outcome.Verified || result.Native.Str("raw_data") != "M269+, L21+" {
		t.Fatal("Y-DNA value was not written and reported", result, err)
	}
	attributes := resource.List(fake.Record(resource.People, "tested")["attribute_list"])
	if len(attributes) != 2 || attributes[1].Str("value") != "M269+, L21+" || len(attributes[1]["citation_list"].([]any)) != 1 {
		t.Fatal("Y-DNA attribute or its provenance citation lost", attributes)
	}
	options.SNPs = "M269+, L21+, P312+"
	if _, err := runtime.YDNA(t.Context(), options); err == nil || !strings.Contains(err.Error(), "--attribute-index") {
		t.Fatal("existing Y-DNA value was replaced without selection", err)
	}
	options.AttributeIndex = 1
	if result, err = runtime.YDNA(t.Context(), options); err != nil || result.Native.Str("raw_data") != options.SNPs {
		t.Fatal("selected Y-DNA value was not replaced", result, err)
	}
	if len(resource.List(fake.Record(resource.People, "tested")["attribute_list"])[1]["citation_list"].([]any)) != 2 {
		t.Fatal("replacement dropped existing attribute evidence")
	}
	clear := YDNAOptions{Person: "I1", Clear: true, AttributeIndex: -1}
	if result, err = runtime.YDNA(t.Context(), clear); err != nil || len(result.Native) != 0 {
		t.Fatal("Y-DNA attribute was not cleared", result, err)
	}
	if attributes := resource.List(fake.Record(resource.People, "tested")["attribute_list"]); len(attributes) != 1 || attributes[0].Str("type") != "Occupation" {
		t.Fatal("clearing changed unrelated attributes", attributes)
	}
}

func TestYDNAWriteStaysVerifiedWhenItsReportedAnalysisCannotBeRead(t *testing.T) {
	fake := dnaFixture(t)
	runtime := dnaRuntime(t, fake, nativeParse)
	fake.Override("GET /api/people/{handle}/ydna", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		http.Error(w, `{"error":"synthetic analysis failure"}`, http.StatusInternalServerError)
	})
	options := YDNAOptions{Person: "I1", SNPs: "M269+", AttributeIndex: -1, Provenance: DNAProvenance{Source: "S1"}}
	result, err := runtime.YDNA(t.Context(), options)
	if err != nil || !result.Outcome.Verified || result.Native != nil || result.NativeError == "" {
		t.Fatal("a failed analysis read made the typed write unverified or went unreported", result, err)
	}
	if attributes := resource.List(fake.Record(resource.People, "tested")["attribute_list"]); len(attributes) != 2 || attributes[1].Str("value") != "M269+" {
		t.Fatal("Y-DNA attribute was not written", attributes)
	}
}

func assertDNAMatchEvidence(t *testing.T, fake *grampsfake.Server, reference resource.Object, table string) resource.Object {
	t.Helper()
	note := fake.Record(resource.Notes, reference["note_list"].([]any)[0].(string))
	citation := fake.Record(resource.Citations, reference["citation_list"].([]any)[0].(string))
	if note.Obj("text").Str("string") != table || note.Str("type") != "Association Note" || citation.Str("source_handle") != "source" || citation.Str("page") != "Synthetic match list" || len(resource.List(citation["attribute_list"])) != 0 {
		t.Fatal("original segment text or its citation lost", note, citation)
	}
	return note
}
