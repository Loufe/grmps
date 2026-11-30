package write

import (
	"io"

	"github.com/Loufe/grmps/internal/output"
)

func (h PreviewHead) ReviewPreview() PreviewHead { return h }

func (h PreviewHead) RenderText(p *output.Layout) {
	if h.DryRun {
		p.Line("Dry run")
	}
	p.Fields(output.Field("Review hash", h.ReviewHash))
}

func (s StepsPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	s.RenderText(p)
	p.Section("Planned steps", len(s.Steps), func(p *output.Layout) {
		for _, step := range s.Steps {
			p.Document(step)
		}
	})
	return p.Err()
}

func (s StepPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(s.RecordDiff)
	if s.PersonInvariants != nil && s.PersonInvariants.EventReferences != nil {
		p.Linef("Event references unchanged (%d)", s.PersonInvariants.EventReferences.Count)
	}
	return p.Err()
}

func (l StepLabel) WriteText(w io.Writer) error {
	p := output.NewText(w)
	label := l.Action + " " + l.TextLabel()
	if l.Into != nil {
		label += " into " + l.Into.TextLabel()
	}
	p.Line(label)
	return p.Err()
}

func (b BatchProgress) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Linef("Completed %d of %d steps", b.Completed, b.Total)
	return p.Err()
}

func (b BatchFailure) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(b.BatchProgress)
	if b.Pending != nil {
		p.Line("Pending step:")
		p.Indent(func(p *output.Layout) { p.Document(*b.Pending) })
	}
	p.Section("Remaining steps", len(b.Remaining), func(p *output.Layout) {
		for _, step := range b.Remaining {
			p.Document(step)
		}
	})
	return p.Err()
}
