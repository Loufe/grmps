package reconcile

import (
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func TestReconciliationSpecialOperationsRejectMixedFields(t *testing.T) {
	for _, base := range []struct {
		name string
		op   planmodel.Operation
	}{
		{"task", planmodel.Operation{Type: "source", Ref: "S1", Task: &planmodel.TaskInput{}}},
		{"transfer", planmodel.Operation{Type: "event", Ref: "E1", Transfer: &planmodel.TransferInput{From: "person:I1", To: "person:I2"}}},
		{"merge", planmodel.Operation{Type: "person", Merge: &planmodel.MergeInput{Survivor: "I1", Other: "I2"}}},
	} {
		t.Run(base.name, func(t *testing.T) {
			kind, _ := resource.Find(base.op.Type)
			if err := (&orderedOperation{}).prepareOperation(0, base.op, kind); err != nil {
				t.Fatal("standalone operation rejected", err)
			}
			for _, field := range []struct {
				name string
				add  func(*planmodel.Operation)
			}{
				{"input", func(op *planmodel.Operation) { op.Input = resource.Object{"private": true} }},
				{"to", func(op *planmodel.Operation) { op.To = []string{"person:I3"} }},
				{"family", func(op *planmodel.Operation) { op.Family = &planmodel.FamilyInput{} }},
				{"upload", func(op *planmodel.Operation) { op.Upload = &planmodel.UploadInput{File: "scan.png"} }},
				{"names", func(op *planmodel.Operation) {
					op.Names = []planmodel.NameInput{{Input: resource.Object{"first_name": "Name"}}}
				}},
				{"urls", func(op *planmodel.Operation) { op.URLs = []resource.Object{{"path": "https://example.org"}} }},
				{"media links", func(op *planmodel.Operation) { op.MediaLinks = []planmodel.MediaLinkInput{{To: "person:I3"}} }},
				{"repository refs", func(op *planmodel.Operation) { op.RepositoryRefs = []resource.Object{{"ref": "R1"}} }},
				{"person refs", func(op *planmodel.Operation) { op.PersonRefs = []resource.Object{{"ref": "I3"}} }},
				{"event links", func(op *planmodel.Operation) {
					op.EventLinks = []planmodel.EventLinkInput{{To: "person:I3", Input: resource.Object{"role": "Witness"}}}
				}},
			} {
				t.Run(field.name, func(t *testing.T) {
					op := base.op
					field.add(&op)
					if err := (&orderedOperation{}).prepareOperation(0, op, kind); err == nil {
						t.Fatal("mixed operation fields were accepted", op)
					}
				})
			}
		})
	}
	for _, pair := range []planmodel.Operation{
		{Type: "event", Ref: "E1", Transfer: &planmodel.TransferInput{From: "person:I1", To: "person:I2"}, Merge: &planmodel.MergeInput{Survivor: "E1", Other: "E2"}},
		{Type: "source", Task: &planmodel.TaskInput{}, Merge: &planmodel.MergeInput{Survivor: "S1", Other: "S2"}},
		{Type: "source", Ref: "S1", Task: &planmodel.TaskInput{}, Transfer: &planmodel.TransferInput{From: "person:I1", To: "person:I2"}},
	} {
		kind, _ := resource.Find(pair.Type)
		if err := (&orderedOperation{}).prepareOperation(0, pair, kind); err == nil {
			t.Fatal("two special operations were combined", pair)
		}
	}
}
