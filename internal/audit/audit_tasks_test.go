package audit

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func findingRecord(kind, handle string) FindingRecord {
	return FindingRecord{RecordLabel: RecordLabel{RecordRef: resource.RecordRef{Type: kind, Handle: handle}}}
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

func BenchmarkAuditTaskAnnotations(b *testing.B) {
	for _, n := range []int{1000, 8000} {
		d := newAuditData()
		auditSeed(b, d, resource.Tags, `{"handle":"todo","name":"ToDo"}`)
		for i := range n {
			auditSeed(b, d, resource.Notes, fmt.Sprintf(`{"handle":"n%d","gramps_id":"N%d","type":"To Do","text":{"string":"Task %d"}}`, i, i, i))
			auditSeed(b, d, resource.Sources, fmt.Sprintf(`{"handle":"s%d","gramps_id":"S%d","title":"Task %d","tag_list":["todo"],"note_list":["n%d"]}`, i, i, i, i))
		}
		if err := d.indexOwners(); err != nil {
			b.Fatal(err)
		}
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
