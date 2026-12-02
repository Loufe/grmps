package review

import (
	"io"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (v TaskView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	summary := v.Summary
	if summary == nil {
		summary = resource.TaskSummary(v.Record)
	}
	resource.TaskSummaryText{Summary: summary}.RenderText(p)
	p.Section("Descriptions", len(v.Descriptions), func(p *output.Layout) {
		for _, desc := range v.Descriptions {
			desc.writeText(p)
		}
	})
	return p.Err()
}

func (desc TaskDescription) writeText(p *output.Layout) {
	p.Line(desc.Note.Str("gramps_id"), nativecode.TypeName(desc.Note["type"]))
	p.Indent(func(p *output.Layout) {
		p.Block(desc.Note.Obj("text").Str("string"))
		resource.CompleteListing(desc.Subjects).RenderText(p, "Subjects", "", []string{"ID", "Type", "Record"}, taskSubjectRow)
	})
}

func taskSubjectRow(subject taskSubject) []string {
	return []string{subject.Summary.Str("gramps_id"), subject.Summary.Str("type"), subject.title}
}
