package audit

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func auditSeed(t *testing.T, d *auditData, kind resource.Type, body string) {
	t.Helper()
	var record resource.Object
	if err := jsoninput.Decode([]byte(body), &record); err != nil {
		t.Fatal(err)
	}
	d.add(kind, record, true)
}

func auditReport(t *testing.T, d *auditData, rules ...string) resource.Object {
	t.Helper()
	if err := d.indexOwners(); err != nil {
		t.Fatal(err)
	}
	typed, _, err := d.report(AuditOptions{All: true, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	result, err := resource.ObjectOf(typed)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// auditRecheck looks up ids in a fresh report of d, like Reader.Recheck.
func auditRecheck(t testing.TB, d *auditData, options AuditOptions, ids ...string) RecheckResult {
	t.Helper()
	_, findings, err := d.report(options)
	if err != nil {
		t.Fatal(err)
	}
	return requestedFindings(findings, ids)
}

func TestAuditMissingEventPlacesRemainIndependentReviewCandidates(t *testing.T) {
	d := newAuditData()
	for _, body := range []string{
		`{"handle":"e1","gramps_id":"E1","type":"Birth","place":"","citation_list":[],"description":"Birthplace unknown","future":9007199254740993}`,
		`{"handle":"e2","gramps_id":"E2","type":"Death","place":"","citation_list":["c"],"date":{"dateval":[13,5,2024,false]}}`,
		`{"handle":"e3","gramps_id":"E3","type":"Residence","place":"p","citation_list":["c"]}`,
		`{"handle":"e4","gramps_id":"E4","type":"Custom event","place":"  ","citation_list":["c"]}`,
	} {
		auditSeed(t, d, resource.Events, body)
	}
	before, err := resource.Encode(d.records)
	if err != nil {
		t.Fatal(err)
	}
	result := auditReport(t, d, "event-place-empty", "event-uncited")
	if result.Str("total") != "4" || result["complete"] != true || result["scope_complete"] != true || result.Obj("rule_counts").Str("event-place-empty") != "3" || result.Obj("rule_counts").Str("event-uncited") != "1" {
		t.Fatal("missing place and citation checks must both run", result)
	}
	ids := map[string]string{}
	for _, finding := range resource.List(result["records"]) {
		if finding.Str("rule") != "event-place-empty" {
			continue
		}
		ref := resource.List(finding["records"])[0]
		if finding.Str("kind") != "review" || ref.Str("path") != "place" || ref.Str("record_hash") == "" || ref.Str("gramps_id") == "E3" {
			t.Fatal("missing place must be a locatable review candidate", finding)
		}
		ids[ref.Str("gramps_id")] = finding.Str("id")
		if ref.Str("gramps_id") == "E2" && (finding.Obj("details").Str("date") != "2024-05-13" || finding.Obj("details").Str("citation_count") != "1") {
			t.Fatal("cited events must retain useful inspection context", finding)
		}
	}
	after, _ := resource.Encode(d.records)
	if string(before) != string(after) {
		t.Fatal("missing-place audit changed native records")
	}
	filtered := auditReport(t, d, "event-place-empty")
	if filtered.Str("total") != "3" {
		t.Fatal(filtered)
	}
	for _, finding := range resource.List(filtered["records"]) {
		ref := resource.List(finding["records"])[0]
		if ids[ref.Str("gramps_id")] != finding.Str("id") {
			t.Fatal("finding ID changed with selected rules")
		}
	}
	d.get(resource.Events, "e1")["place"] = "p"
	if repaired := auditReport(t, d, "event-place-empty"); repaired.Str("total") != "2" {
		t.Fatal("filled place still reported as empty", repaired)
	}
}

func TestAuditNotesRequireSubstantialSharedContextAndPreserveOriginals(t *testing.T) {
	d := newAuditData()
	text := "The inspected marriage entry identifies Anne as Robert's wife and names both parents. The exact birthday remains unproved."
	for _, body := range []string{
		`{"handle":"n1","gramps_id":"N1","type":"Research","text":{"string":"` + text + `","tags":[]},"future":9007199254740993}`,
		`{"handle":"n2","gramps_id":"N2","type":"Research","text":{"string":"Note:\nThe inspected marriage entry identifies Anne as Robert&apos;s wife and names both parents. The exact birthday remains unproved.","tags":[]}}`,
		`{"handle":"n3","gramps_id":"N3","type":"Research","text":{"string":"` + text + `","tags":[]}}`,
		`{"handle":"n4","gramps_id":"N4","type":"General","text":{"string":"Original date: D.+18281123..+00000000..","tags":[]}}`,
		`{"handle":"n5","gramps_id":"N5","type":"General","text":{"string":"Original date: D.+18281123..+00000000..","tags":[]}}`,
	} {
		auditSeed(t, d, resource.Notes, body)
	}
	auditSeed(t, d, resource.People, `{"handle":"p1","gramps_id":"I1","note_list":["n1","n2","n4","n5"]}`)
	auditSeed(t, d, resource.People, `{"handle":"p2","gramps_id":"I2","note_list":["n3"]}`)
	before, err := resource.Encode(d.records)
	if err != nil {
		t.Fatal(err)
	}
	result := auditReport(t, d, "note-duplicate")
	findings := resource.List(result["records"])
	if len(findings) != 1 || len(resource.List(findings[0]["records"])) != 2 || findings[0].Obj("details").Str("basis") != "normalized import text (HTML decoding, Note: prefix, whitespace)" {
		t.Fatalf("unrelated assertions/metadata were grouped, or shared notes missed: %#v", result)
	}
	after, _ := resource.Encode(d.records)
	if string(before) != string(after) || !strings.Contains(string(after), "9007199254740993") {
		t.Fatal("audit modified native records")
	}
	firstID := findings[0].Str("id")
	d.get(resource.People, "p1")["note_list"] = resource.StringArray([]string{"n2", "n1", "n5", "n4"})
	d.owners = map[string][]resource.Reference{}
	second := auditReport(t, d, "note-duplicate")
	if resource.List(second["records"])[0].Str("id") != firstID {
		t.Fatal("finding ID depends on native reference order")
	}
}

func TestAuditCitationsNeedSourceAndSpecificLocatorNotSharedScan(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Sources, `{"handle":"s1","gramps_id":"S1","title":"Parish registers","author":"Parish","pubinfo":"Volume 3"}`)
	auditSeed(t, d, resource.Sources, `{"handle":"s2","gramps_id":"S2","title":"Parish registers","author":"Parish","pubinfo":"Volume 4"}`)
	for _, body := range []string{
		`{"handle":"c1","gramps_id":"C1","source_handle":"s1","page":"p. 12, entry 8","confidence":2,"media_list":[{"ref":"m"}],"note_list":[]}`,
		`{"handle":"c2","gramps_id":"C2","source_handle":"s1","page":"p. 12, entry 8","confidence":2,"media_list":[{"ref":"m"}],"note_list":[]}`,
		`{"handle":"c3","gramps_id":"C3","source_handle":"s2","page":"p. 12, entry 8","confidence":2,"media_list":[{"ref":"m"}],"note_list":[]}`,
		`{"handle":"c4","gramps_id":"C4","source_handle":"s1","page":"p. 12, entry 9","confidence":2,"media_list":[{"ref":"m"}],"note_list":[]}`,
		`{"handle":"c5","gramps_id":"C5","source_handle":"s1","page":"Parish registers","confidence":2,"media_list":[{"ref":"m"}],"note_list":[]}`,
		`{"handle":"c6","gramps_id":"C6","source_handle":"s1","page":"Parish registers","confidence":2,"media_list":[{"ref":"m"}],"note_list":[]}`,
	} {
		auditSeed(t, d, resource.Citations, body)
	}
	result := auditReport(t, d, "citation-duplicate")
	findings := resource.List(result["records"])
	if len(findings) != 1 {
		t.Fatalf("different sources, entries or generic pages collapsed: %#v", result)
	}
	refs := resource.List(findings[0]["records"])
	if len(refs) != 2 || refs[0].Str("gramps_id") != "C1" || refs[1].Str("gramps_id") != "C2" {
		t.Fatal(refs)
	}
	// A distinct role/crop or unknown future field remains part of identity.
	d.get(resource.Citations, "c2")["future"] = "separate claim"
	if len(resource.List(auditReport(t, d, "citation-duplicate")["records"])) != 0 {
		t.Fatal("ignored unknown citation metadata")
	}
}

func TestAuditMediaCoverageSharesCitationTextWithoutClaimingAccuracy(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Media, `{"handle":"m1","gramps_id":"O1","mime":"image/jpeg","desc":"Register","checksum":"same","note_list":[]}`)
	auditSeed(t, d, resource.Media, `{"handle":"m2","gramps_id":"O2","mime":"image/jpeg","desc":"Another record","checksum":"same","note_list":["n2"]}`)
	auditSeed(t, d, resource.Media, `{"handle":"m3","gramps_id":"O3","mime":"image/jpeg","desc":"Portrait","checksum":"other","note_list":["future"]}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n1","gramps_id":"N1","type":"Transcript","text":{"string":"Verified transcription — relevant register row checked against the original image. Anne, daughter of Robert.","tags":[]}}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n2","gramps_id":"N2","type":"Source Text","text":{"string":"Unchecked OCR: Anne, daughter of Robert.","tags":[]}}`)
	auditSeed(t, d, resource.Notes, `{"handle":"future","gramps_id":"N3","type":"Research","text":{"string":"Next: attach a verified transcription when the page is obtained. No original transcription is present yet.","tags":[]}}`)
	auditSeed(t, d, resource.Citations, `{"handle":"c","gramps_id":"C1","media_list":[{"ref":"m1"}],"note_list":["n1"]}`)
	result := auditReport(t, d, "media-transcription-review", "media-duplicate")
	coverage := result.Obj("transcription_coverage")
	if coverage.Str("declared_checked") != "1" || coverage.Str("unverified_text") != "1" || coverage.Str("no_text_note") != "1" {
		t.Fatal(coverage)
	}
	counts := result.Obj("rule_counts")
	if counts.Str("media-transcription-review") != "2" || counts.Str("media-duplicate") != "1" {
		t.Fatal(counts)
	}
	for _, finding := range resource.List(result["records"]) {
		if finding.Str("rule") == "media-transcription-review" && finding.Obj("details")["content_requires_visual_review"] != true {
			t.Fatal("portrait absence was called a confirmed missing transcription")
		}
		if finding.Str("rule") == "media-duplicate" && !strings.Contains(finding.Obj("details").Str("basis"), "not compared") {
			t.Fatal("checksum was promoted to a byte verification")
		}
	}
}

func TestAuditCheckedTextRetainsDeclarationLimits(t *testing.T) {
	for _, tc := range []struct {
		text string
		want string
	}{
		{"Verified partial transcription, right leaf p. 27 lines 45–50: Allen, age 35.", "declared_checked"},
		{"Verified field transcription — completed personal fields only: Child, Anne.", "declared_checked"},
		{"Relevant marriage-register entry transcription: Robert and Anne, 1872\nOriginal entry 84 visually rechecked on 11 October 2026; brackets mark uncertain handwriting. Other marriages omitted.\nGroom: Robert; Bride: Anne.", "declared_checked"},
		{"Selected entry transcription, manually rechecked against the original: Anne, daughter of Robert.", "declared_checked"},
		{"Selected entry transcription, independently rechecked: Anne, daughter of Robert.", "declared_checked"},
		{"Selected entry transcription, rechecked against the scan: Anne, daughter of Robert.", "declared_checked"},
		{"Checked relevant original text: original census image, household only; uncertain letters bracketed.", "declared_checked"},
		{"Verified text extraction from the supplied PDF, checked in reading order; uncertain text bracketed.", "declared_checked"},
		{"Not checked relevant original text: unchecked OCR follows.", "unverified_text"},
		{"Unchecked relevant original text: census index summary.", "unverified_text"},
		{"Verified text extraction, not checked in reading order.", "unverified_text"},
		{"Verified text extraction, unchecked OCR to be checked in reading order.", "unverified_text"},
		{"Next: add Checked relevant original text when the image is obtained.", "unverified_text"},
		{"Unverified partial transcription, right leaf p. 27: Allen, age 35.", "unverified_text"},
		{"Next: attach a verified partial transcription when the scan is obtained.", "unverified_text"},
		{"Not a verified field transcription: unchecked OCR follows.", "unverified_text"},
		{"Original entry needs to be visually rechecked when the scan is obtained.", "unverified_text"},
		{"Original entry will be visually rechecked when the scan is obtained.", "unverified_text"},
		{"Transcription to be manually rechecked against the original.", "unverified_text"},
		{"Original entry has not been independently rechecked; unchecked OCR follows.", "unverified_text"},
		{"Original entry has never been visually rechecked; unchecked OCR follows.", "unverified_text"},
		{"Unverified transcription awaiting text rechecked against the scan.", "unverified_text"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			d := newAuditData()
			media := resource.Object{"handle": "m", "gramps_id": "O1", "mime": "image/jpeg", "note_list": []any{"n"}}
			d.add(resource.Notes, resource.Object{
				"handle": "n", "gramps_id": "N1", "type": "Source Text",
				"text": map[string]any{"string": tc.text, "tags": []any{}},
			}, true)
			status, notes := d.transcription(media)
			if status != tc.want || len(notes) != 1 || notes[0].DeclaredChecked != (tc.want == "declared_checked") {
				t.Fatalf("status=%s, notes=%#v; want %s", status, notes, tc.want)
			}
		})
	}
}

func TestAuditLimitKeepsTotalAndScopeComplete(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Notes, `{"handle":"n","gramps_id":"N1","type":"Research","text":{"string":"Smith &amp; Sons","tags":[]}}`)
	auditSeed(t, d, resource.Events, `{"handle":"e","gramps_id":"E1","type":"Birth","citation_list":[]}`)
	if err := d.indexOwners(); err != nil {
		t.Fatal(err)
	}
	result, _, err := d.report(AuditOptions{All: true, Rules: []string{"note-html-entities", "event-uncited"}, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 2 || result.Count != 1 || result.Complete || !result.ScopeComplete {
		t.Fatal(result)
	}
}

func TestAuditPersonEvidenceIncludesNameAndReferenceEvidence(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.People, `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Anne","citation_list":["c"]},"citation_list":[],"event_ref_list":[]}`)
	auditSeed(t, d, resource.People, `{"handle":"p2","gramps_id":"I2","primary_name":{"first_name":"Robert","citation_list":[]},"event_ref_list":[{"ref":"e","citation_list":["c"]}]}`)
	result := auditReport(t, d, "person-evidence-empty")
	if len(resource.List(result["records"])) != 0 {
		t.Fatal("missed name/reference evidence", result)
	}
}

func TestAuditSourceDuplicatesPreserveEditionsAndGenericSourceIdentity(t *testing.T) {
	d := newAuditData()
	for _, body := range []string{
		`{"handle":"s1","gramps_id":"S1","title":"Parish registers","author":"Parish","pubinfo":"Volume one","note_list":[]}`,
		`{"handle":"s2","gramps_id":"S2","title":"Parish registers","author":"Parish","pubinfo":"Volume one","note_list":[]}`,
		`{"handle":"s3","gramps_id":"S3","title":"Parish registers","author":"Parish","pubinfo":"Volume two","note_list":[]}`,
		`{"handle":"g1","gramps_id":"S4","title":"Parish registers","note_list":[]}`,
		`{"handle":"g2","gramps_id":"S5","title":"Parish registers","note_list":[]}`,
	} {
		auditSeed(t, d, resource.Sources, body)
	}
	for _, body := range []string{
		`{"handle":"c1","gramps_id":"C1","source_handle":"g1","page":"p. 12, entry 8","note_list":[]}`,
		`{"handle":"c2","gramps_id":"C2","source_handle":"g2","page":"p. 12, entry 8","note_list":[]}`,
	} {
		auditSeed(t, d, resource.Citations, body)
	}
	result := auditReport(t, d, "source-duplicate", "citation-duplicate")
	findings := resource.List(result["records"])
	if len(findings) != 1 || findings[0].Str("rule") != "source-duplicate" {
		t.Fatal("generic sources or distinct editions were collapsed", result)
	}
	refs := resource.List(findings[0]["records"])
	if len(refs) != 2 || refs[0].Str("gramps_id") != "S1" || refs[1].Str("gramps_id") != "S2" {
		t.Fatal(refs)
	}
}

func TestAuditNewspaperViewersNeedMediaButCollectionPagesDoNot(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want int
	}{
		{"https://www.newspapers.com/image/123456789/?article=example", 1},
		{"https://NEWSPAPERS.COM/image/123456789", 1},
		{"https://www.newspapers.com/", 0},
		{"https://www.newspapers.com/search/?query=Example", 0},
		{"https://www.newspapers.com/image/", 0},
		{"https://www.newspapers.com/image/not-a-record/", 0},
		{"https://newspapers.com.evil.example/image/123456789/", 0},
	} {
		t.Run(tc.url, func(t *testing.T) {
			d := newAuditData()
			body, err := resource.Encode(resource.Object{"handle": "c", "gramps_id": "C1", "page": tc.url})
			if err != nil {
				t.Fatal(err)
			}
			auditSeed(t, d, resource.Citations, string(body))
			findings := resource.List(auditReport(t, d, "citation-image-reference")["records"])
			if len(findings) != tc.want {
				t.Fatal(findings)
			}
			if len(findings) != 0 && findings[0].Str("kind") != "review" {
				t.Fatal("image viewer was treated as confirmed missing evidence", findings)
			}
			d.get(resource.Citations, "c")["media_list"] = []any{map[string]any{"ref": "m"}}
			if len(d.imageReferences(d.get(resource.Citations, "c"))) != 0 {
				t.Fatal("ignored existing citation attachment")
			}
		})
	}
}

func TestAuditImageReferencesAreCandidatesAndRespectSourceAttachments(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Sources, `{"handle":"s","gramps_id":"S1","title":"Archive register","media_list":[]}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n","gramps_id":"N1","type":"General","text":{"string":"Record page: https://archive.example/entry/8 ; original: [image](https://archive.example/scan.JPG). Blank application form: https://archive.example/forms/request.pdf","tags":[]}}`)
	auditSeed(t, d, resource.Citations, `{"handle":"c","gramps_id":"C1","source_handle":"s","page":"p. 12, entry 8","note_list":["n"],"media_list":[]}`)
	result := auditReport(t, d, "citation-image-reference")
	findings := resource.List(result["records"])
	if len(findings) != 1 {
		t.Fatal(result)
	}
	details := findings[0].Obj("details")
	if details["relevance_and_access_not_checked"] != true || details["other_attachments_require_search"] != true || len(details["urls"].([]any)) != 2 {
		t.Fatal("HTML entry or blank form was treated as confirmed missing evidence", details)
	}
	d.get(resource.Sources, "s")["media_list"] = []any{map[string]any{"ref": "m"}}
	if len(resource.List(auditReport(t, d, "citation-image-reference")["records"])) != 0 {
		t.Fatal("ignored source-level preservation")
	}
	if len(d.imageReferences(d.get(resource.Citations, "c"))) != 0 {
		t.Fatal("reported a directly preserved citation/source")
	}
}
