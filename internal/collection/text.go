package collection

import (
	"fmt"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/output"
)

func (r FileSummary) WriteText(w io.Writer) error {
	p := output.NewText(w)
	r.Origin.renderText(p)
	p.Fields(output.Field("Complete", r.Complete), output.Field("People with external identities", r.PeopleWithExternalIdentity),
		output.Field("Media checked", r.MediaChecked), output.Field("Media root", r.MediaRoot))
	output.Counts(p, "Records by type", r.Counts)
	if r.MediaChecked {
		output.Counts(p, "Media by status", r.MediaStatus)
	}
	renderDiagnostics(p, r.Diagnostics)
	return p.Err()
}

// WriteText shows the full record --result record selects as data.
func (r Record) WriteText(w io.Writer) error { return output.WriteData(w, r) }

// WriteText shows the full bundle --result record selects as data.
func (b Bundle) WriteText(w io.Writer) error { return output.WriteData(w, b) }

// WriteText shows the full file --result record selects as data.
func (s *Snapshot) WriteText(w io.Writer) error { return output.WriteData(w, s) }

func (r BundleSummary) WriteText(w io.Writer) error {
	p := output.NewText(w)
	r.Origin.renderText(p)
	p.Fields(output.Field("Complete", r.Complete))
	p.Lines("Selected people", r.Selected)
	output.Counts(p, "Records by type", r.Counts)
	p.Section("Boundary relatives", len(r.Boundary), func(p *output.Layout) {
		for _, b := range r.Boundary {
			p.Line(b.Ref, b.Person.Label, b.Reason)
		}
	})
	renderDiagnostics(p, r.Diagnostics)
	return p.Err()
}

func (o Origin) renderText(p *output.Layout) {
	p.Fields(output.Field("Source file", o.Path), output.Field("Format", o.Format), output.Field("Bytes", o.Bytes), output.Field("SHA256", o.SHA256))
}

func renderDiagnostics(p *output.Layout, diagnostics []Diagnostic) {
	if len(diagnostics) == 0 {
		return
	}
	p.Section("Diagnostics", len(diagnostics), func(p *output.Layout) {
		for _, item := range diagnostics {
			p.Line(item.Severity, item.Ref, item.Table, item.Message)
		}
	})
}

// RenderPeople lists local person summaries in a compact table.
func RenderPeople(p *output.Layout, people []PersonSummary) {
	rows := make([][]string, len(people))
	for i, person := range people {
		rows[i] = []string{person.Ref, person.Name, person.Gender, displayDate(person.Birth), displayDate(person.Death)}
	}
	p.Section("People", len(people), func(p *output.Layout) {
		p.Table([]string{"Reference", "Name", "Gender", "Birth", "Death"}, rows)
	})
}

func displayDate(date *Date) string {
	if date == nil {
		return ""
	}
	return date.Display()
}

func (v PersonView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(v.Person.Ref, v.Person.Name)
	p.Fields(output.Field("Gender", v.Person.Gender), output.Field("Birth", displayDate(v.Person.Birth)), output.Field("Death", displayDate(v.Person.Death)))
	p.Section("Names", len(v.Names), func(p *output.Layout) {
		for _, name := range v.Names {
			name.renderText(p)
		}
	})
	if len(v.Identities) > 0 {
		p.Section("External identities", len(v.Identities), func(p *output.Layout) {
			for _, identity := range v.Identities {
				p.Line(identity.Provider, identity.Tree, identity.ID)
			}
		})
	}
	renderEvidence(p, v.Evidence)
	v.renderLinks(p)
	if v.Events != nil {
		renderEvents(p, v.Events)
	}
	if v.Families != nil {
		renderFamilies(p, v.Families)
	}
	renderDiagnostics(p, v.Diagnostics)
	if !v.Complete {
		p.Line("The source file is incomplete. See collection inspect for diagnostics.")
	}
	return p.Err()
}

func (n NameView) renderText(p *output.Layout) {
	details := ""
	if name := n.Parts; name != nil {
		parts := []string{}
		if name.Primary {
			parts = append(parts, "primary")
		}
		if name.Type != "" {
			parts = append(parts, name.Type)
		}
		if name.Nickname != "" {
			parts = append(parts, fmt.Sprintf("nickname %q", name.Nickname))
		}
		if len(parts) > 0 {
			details = "(" + strings.Join(parts, ", ") + ")"
		}
	}
	p.Line(n.Ref, n.Name, details)
	p.Indent(n.renderLinks)
}

func renderEvents(p *output.Layout, events []EventView) {
	p.Section("Events", len(events), func(p *output.Layout) {
		for _, event := range events {
			role := ""
			if event.Role != "" {
				role = "(" + event.Role + ")"
			}
			p.Line(event.Ref, event.Type, displayDate(event.Date), role, event.Details)
			p.Indent(func(p *output.Layout) {
				renderRecords(p, "Places", event.Places)
				renderRecords(p, "Sites", event.Sites)
				renderRecords(p, "Witnesses", event.Witnesses)
				renderEvidence(p, event.Evidence)
				event.renderLinks(p)
			})
		}
	})
}

func renderFamilies(p *output.Layout, families []FamilyView) {
	p.Section("Families", len(families), func(p *output.Layout) {
		for _, family := range families {
			p.Line(family.Ref, family.Relationship, family.Membership)
			p.Indent(func(p *output.Layout) {
				p.Section("Members", len(family.Members), func(p *output.Layout) {
					for _, member := range family.Members {
						member.renderText(p)
					}
				})
				if family.Events != nil {
					renderEvents(p, family.Events)
				}
				family.renderLinks(p)
			})
		}
	})
}

func (m FamilyMember) renderText(p *output.Layout) {
	parts := []string{m.Person.Ref, m.Person.Name, m.Role}
	if child := m.Metadata.Child; child != nil {
		for _, parent := range []struct {
			label    string
			relation ChildRelation
		}{{"father", child.Father}, {"mother", child.Mother}} {
			if parent.relation.Unmapped {
				parts = append(parts, "("+parent.label+": unknown relationship)")
			} else if parent.relation.Type != "" {
				parts = append(parts, "("+parent.label+": "+parent.relation.Type+")")
			}
		}
	}
	p.Line(parts...)
}

func renderRecords(p *output.Layout, label string, records []Record) {
	if len(records) > 0 {
		p.Section(label, len(records), func(p *output.Layout) {
			for _, record := range records {
				parts := []string{record.Ref, record.Label}
				if record.URL != nil && record.URL.Path != record.Label {
					parts = append(parts, record.URL.Path)
				}
				p.Line(parts...)
			}
		})
	}
}

func renderEvidence(p *output.Layout, evidence []EvidenceText) {
	if len(evidence) > 0 {
		p.Section("Evidence", len(evidence), func(p *output.Layout) {
			for _, item := range evidence {
				p.Line(item.Label, item.Text)
			}
		})
	}
}

func (s Sections) renderLinks(p *output.Layout) {
	renderRecords(p, "URLs", s.URLs)
	if len(s.Citations) > 0 {
		p.Section("Citations", len(s.Citations), func(p *output.Layout) {
			for _, citation := range s.Citations {
				citation.renderText(p)
			}
		})
	}
	if len(s.Media) > 0 {
		p.Section("Media", len(s.Media), func(p *output.Layout) {
			for _, media := range s.Media {
				media.renderText(p)
			}
		})
	}
}

func (c CitationView) renderText(p *output.Layout) {
	record := c.Citation
	p.Line(record.Ref, record.Label, displayDate(record.Date))
	p.Indent(func(p *output.Layout) {
		for _, source := range c.Sources {
			p.Line(source.Source.Ref, source.Source.Label)
			p.Indent(source.renderLinks)
		}
		c.renderLinks(p)
	})
}

func (m MediaView) renderText(p *output.Layout) {
	parts := []string{m.Record.Ref, m.Record.Label}
	if media := m.Record.Media; media != nil {
		if path := media.StoredPath(); path != m.Record.Label {
			parts = append(parts, path)
		}
	}
	status := []string{}
	if m.File != nil && m.File.Status != "" {
		status = append(status, strings.ReplaceAll(m.File.Status, "_", " "))
	}
	if m.Attachment.Media != nil && m.Attachment.Media.Region != nil {
		status = append(status, "cropped")
	}
	if len(status) > 0 {
		parts = append(parts, "("+strings.Join(status, ", ")+")")
	}
	p.Line(parts...)
}
