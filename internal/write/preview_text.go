package write

import "github.com/Loufe/grmps/internal/output"

func (h PreviewHead) ReviewPreview() PreviewHead { return h }

func (h PreviewHead) RenderText(p *output.Layout) {
	if h.DryRun {
		p.Line("Dry run")
	}
	p.Fields(output.Field("Review hash", h.ReviewHash))
}

func (s StepsPreview) RenderText(p *output.Layout) {
	s.PreviewHead.RenderText(p)
	RenderWarnings(p, s.Warnings)
	p.Section("Planned steps", len(s.Steps), func(p *output.Layout) {
		for _, step := range s.Steps {
			p.Document(step)
		}
	})
}

func (s StepPreview) RenderText(p *output.Layout) {
	p.Document(s.RecordDiff)
	if s.PersonInvariants != nil && s.PersonInvariants.EventReferences != nil {
		p.Linef("Event references unchanged (%d)", s.PersonInvariants.EventReferences.Count)
	}
}

func (l StepLabel) RenderText(p *output.Layout) {
	label := l.Action + " " + l.TextLabel()
	if l.Into != nil {
		label += " into " + l.Into.TextLabel()
	}
	p.Line(label)
}

func (b BatchProgress) RenderText(p *output.Layout) {
	p.Linef("Completed %d of %d steps", b.Completed, b.Total)
}

func (b BatchFailure) RenderText(p *output.Layout) {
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
}
