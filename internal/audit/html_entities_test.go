package audit

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestAuditHTMLEntitiesFlagOnlyTerminatedReferences(t *testing.T) {
	d := newAuditData()
	for _, body := range []string{
		`{"handle":"n1","gramps_id":"N1","type":"General","text":{"string":"Photograph &copy 1900 by the studio.","tags":[]}}`,
		`{"handle":"n2","gramps_id":"N2","type":"General","text":{"string":"Photograph &copy; 1900 by the studio.","tags":[]}}`,
		`{"handle":"n3","gramps_id":"N3","type":"General","text":{"string":"Caf&#233; on the corner","tags":[]}}`,
		`{"handle":"n4","gramps_id":"N4","type":"General","text":{"string":"Caf&#xe9; on the corner","tags":[]}}`,
		`{"handle":"n5","gramps_id":"N5","type":"General","text":{"string":"Smith &notit; and &#0; remain","tags":[]}}`,
	} {
		auditSeed(t, d, resource.Notes, body)
	}
	flagged := map[string]bool{}
	for _, finding := range resource.List(auditReport(t, d, "note-html-entities")["records"]) {
		flagged[resource.List(finding["records"])[0].Str("gramps_id")] = true
	}
	if len(flagged) != 3 || !flagged["N2"] || !flagged["N3"] || !flagged["N4"] {
		t.Fatal("only terminated entities are decodable", flagged)
	}
}

func TestAuditNoteDuplicatesDoNotDecodeUnterminatedEntities(t *testing.T) {
	d := newAuditData()
	body := " 1900 belongs to the studio named on the reverse of the cabinet card, with the sitter unidentified."
	for _, record := range []string{
		`{"handle":"n1","gramps_id":"N1","type":"Research","text":{"string":"Copyright &copy` + body + `","tags":[]}}`,
		`{"handle":"n2","gramps_id":"N2","type":"Research","text":{"string":"Copyright ©` + body + `","tags":[]}}`,
		`{"handle":"n3","gramps_id":"N3","type":"Research","text":{"string":"Copyright &copy;` + body + `","tags":[]}}`,
	} {
		auditSeed(t, d, resource.Notes, record)
	}
	auditSeed(t, d, resource.People, `{"handle":"p1","gramps_id":"I1","note_list":["n1","n2","n3"]}`)
	findings := resource.List(auditReport(t, d, "note-duplicate")["records"])
	if len(findings) != 1 {
		t.Fatalf("expected one duplicate group: %#v", findings)
	}
	ids := map[string]bool{}
	for _, ref := range resource.List(findings[0]["records"]) {
		ids[ref.Str("gramps_id")] = true
	}
	if len(ids) != 2 || !ids["N2"] || !ids["N3"] {
		t.Fatal("unterminated entity text was grouped as decoded", ids)
	}
}
