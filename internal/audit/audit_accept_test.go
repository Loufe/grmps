package audit

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func auditAcceptanceRecord(id string) AuditAcceptedFinding {
	return AuditAcceptedFinding{ID: id, Rule: "event-uncited", Reason: "first " + id, Records: []AuditAcceptedRecord{}}
}

// findingRecord names a record of a finding by type and handle.
func findingRecord(kind, handle string) FindingRecord {
	return FindingRecord{RecordLabel: RecordLabel{RecordRef: resource.RecordRef{Type: kind, Handle: handle}}}
}

func TestAuditAcceptanceKeepsFirstEntryAndRequestOrder(t *testing.T) {
	d := newAuditData()
	for _, handle := range []string{"e1", "e2", "e3"} {
		auditSeed(t, d, resource.Events, `{"handle":"`+handle+`","gramps_id":"`+strings.ToUpper(handle)+`","type":"Birth","citation_list":[]}`)
	}
	result := auditReport(t, d, "event-uncited")
	ids := []string{}
	for _, finding := range resource.List(result["records"]) {
		ids = append(ids, finding.Str("id"))
	}
	if len(ids) != 3 {
		t.Fatal(result)
	}
	duplicate := auditAcceptanceRecord(ids[0])
	duplicate.Reason = "second"
	file := AuditAcceptance{Accepted: []AuditAcceptedFinding{auditAcceptanceRecord(ids[0]), duplicate}}
	if entry := file.index()[ids[0]]; entry.Reason != "first "+ids[0] {
		t.Fatal("acceptance lookup did not keep the first entry", entry)
	}
	unknown := "sha256:" + strings.Repeat("0", 64)
	options := AuditOptions{All: true, Rules: []string{"event-uncited"}}
	missing := auditRecheck(t, d, options, unknown, ids[1], unknown)
	if len(missing.Findings) != 1 || !slices.Equal(missing.Missing, []string{unknown}) {
		t.Fatal("recheck repeated or lost a missing finding", missing)
	}
	recheck := auditRecheck(t, d, options, ids[2], ids[0], ids[1], ids[2], ids[0])
	if got := []string{recheck.Findings[0].ID, recheck.Findings[1].ID, recheck.Findings[2].ID}; len(recheck.Findings) != 3 || !slices.Equal(got, []string{ids[2], ids[0], ids[1]}) || len(recheck.Missing) != 0 {
		t.Fatal("recheck changed request order or kept repeats", recheck)
	}
	file, summary, err := AcceptAuditFindings(file, recheck, "Reviewed")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(summary.Added, []string{ids[2], ids[1]}) || !slices.Equal(summary.Updated, []string{ids[0]}) || summary.Entries != 4 {
		t.Fatal("acceptance summary order changed", summary)
	}
	got := []string{}
	for _, entry := range file.Accepted {
		got = append(got, entry.ID+"="+entry.Reason)
	}
	if want := []string{ids[0] + "=Reviewed", ids[0] + "=second", ids[2] + "=Reviewed", ids[1] + "=Reviewed"}; !slices.Equal(got, want) {
		t.Fatal("acceptance replaced the wrong entry or reordered entries", got)
	}
}

func TestAuditTaskAnnotationsKeepNoteAndOwnerOrder(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Tags, `{"handle":"todo","name":"ToDo"}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n1","gramps_id":"N1","type":"To Do","text":{"string":"One"}}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n2","gramps_id":"N2","type":"To Do","text":{"string":"Two"}}`)
	auditSeed(t, d, resource.Sources, `{"handle":"s1","gramps_id":"S1","title":"First","tag_list":["todo"],"note_list":["n1"]}`)
	auditSeed(t, d, resource.Sources, `{"handle":"s2","gramps_id":"S2","title":"Second","tag_list":["todo"],"note_list":["n2","n1"]}`)
	auditSeed(t, d, resource.Sources, `{"handle":"s3","gramps_id":"S3","title":"Plain","tag_list":[],"note_list":["n2"]}`)
	if err := d.indexOwners(); err != nil {
		t.Fatal(err)
	}
	findings := []AuditFinding{
		{Records: []FindingRecord{findingRecord("note", "n1"), findingRecord("note", "n1")}, Details: resource.Object{}},
		{Records: []FindingRecord{findingRecord("event", "e1"), findingRecord("note", "n2")}, Details: resource.Object{}},
		{Records: []FindingRecord{findingRecord("event", "e1")}, Details: resource.Object{}},
	}
	if err := d.annotateTasks(context.Background(), nil, true, findings); err != nil {
		t.Fatal(err)
	}
	ids := func(finding AuditFinding) []string {
		out := []string{}
		tasks, _ := finding.Details["task_description_for"].([]resource.Object)
		for _, task := range tasks {
			out = append(out, task.Str("gramps_id"))
		}
		return out
	}
	if got := ids(findings[0]); !slices.Equal(got, []string{"S1", "S2", "S1", "S2"}) {
		t.Fatal("repeated note references changed task order", got)
	}
	if got := ids(findings[1]); !slices.Equal(got, []string{"S2"}) {
		t.Fatal("untagged source treated as a task", got)
	}
	if _, ok := findings[2].Details["task_description_for"]; ok {
		t.Fatal("non-note finding annotated", findings[2])
	}
}

// auditScale seeds n uncited events, each with a task-described note.
func auditScale(b *testing.B, n int) (*auditData, RecheckResult) {
	b.Helper()
	d := newAuditData()
	add := func(kind resource.Type, body string) {
		var record resource.Object
		if err := jsoninput.Decode([]byte(body), &record); err != nil {
			b.Fatal(err)
		}
		d.add(kind, record, true)
	}
	add(resource.Tags, `{"handle":"todo","name":"ToDo"}`)
	for i := range n {
		add(resource.Events, fmt.Sprintf(`{"handle":"e%d","gramps_id":"E%d","type":"Birth","citation_list":[]}`, i, i))
		add(resource.Notes, fmt.Sprintf(`{"handle":"n%d","gramps_id":"N%d","type":"To Do","text":{"string":"Task %d"}}`, i, i, i))
		add(resource.Sources, fmt.Sprintf(`{"handle":"s%d","gramps_id":"S%d","title":"Task %d","tag_list":["todo"],"note_list":["n%d"]}`, i, i, i, i))
	}
	if err := d.indexOwners(); err != nil {
		b.Fatal(err)
	}
	_, findings, err := d.report(AuditOptions{All: true, Rules: []string{"event-uncited"}})
	if err != nil {
		b.Fatal(err)
	}
	ids := []string{}
	for _, finding := range findings {
		ids = append(ids, finding.ID)
	}
	if len(ids) != n {
		b.Fatal(len(ids))
	}
	return d, requestedFindings(findings, ids)
}

func BenchmarkAuditAcceptance(b *testing.B) {
	for _, n := range []int{1000, 8000} {
		d, recheck := auditScale(b, n)
		b.Run(fmt.Sprintf("accept/%d", n), func(b *testing.B) {
			for b.Loop() {
				if _, _, err := AcceptAuditFindings(AuditAcceptance{}, recheck, "Reviewed"); err != nil {
					b.Fatal(err)
				}
			}
		})
		file, _, err := AcceptAuditFindings(AuditAcceptance{}, recheck, "Reviewed")
		if err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("report/%d", n), func(b *testing.B) {
			for b.Loop() {
				if _, _, err := d.report(AuditOptions{All: true, Rules: []string{"event-uncited"}, Accepted: &file}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkAuditTaskAnnotations(b *testing.B) {
	for _, n := range []int{1000, 8000} {
		d, _ := auditScale(b, n)
		findings := make([]AuditFinding, n)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for b.Loop() {
				for i := range findings {
					findings[i] = AuditFinding{Records: []FindingRecord{findingRecord("note", fmt.Sprintf("n%d", i))}, Details: resource.Object{}}
				}
				if err := d.annotateTasks(context.Background(), nil, true, findings); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
