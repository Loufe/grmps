package audit

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

// RuleCatalog is the offline rule reference returned by audit rules.
type RuleCatalog struct {
	resource.Listing[AuditRule]
}

func Rules() RuleCatalog { return RuleCatalog{Listing: resource.CompleteListing(AuditRules())} }

func (r RuleCatalog) RenderText(p *output.Layout) {
	r.Table(p, "Audit rules", "", []string{"Rule", "Kind", "Description", "Next step"}, func(rule AuditRule) []string {
		return []string{string(rule.ID), rule.Kind, rule.Description, rule.Suggestion}
	})
}

func (r Report) RenderText(p *output.Layout) {
	p.Fields(output.Field("Tree", r.Tree.Str("name")), output.Field("Transaction", r.Transaction),
		output.Field("Findings", r.Total), output.Field("Scope complete", r.ScopeComplete))
	r.Scope.renderText(p)
	p.Section("Findings by rule", len(r.RuleCounts), func(p *output.Layout) {
		rows := [][]string{}
		for _, rule := range slices.Sorted(maps.Keys(r.RuleCounts)) {
			rows = append(rows, []string{string(rule), "", strconv.Itoa(r.RuleCounts[rule])})
			for _, class := range slices.Sorted(maps.Keys(r.ClassCounts[rule])) {
				rows = append(rows, []string{"", class, strconv.Itoa(r.ClassCounts[rule][class])})
			}
		}
		p.Table([]string{"Rule", "Class", "Count"}, rows)
	})
	if len(r.Inspected) > 0 {
		output.Counts(p, "Inspected records", r.Inspected)
	}
	if len(r.Context) > 0 {
		output.Counts(p, "Context records", r.Context)
	}
	output.Counts(p, "Transcription coverage", r.TranscriptionCoverage)
	if len(r.Records) > 0 {
		p.Section("Findings", r.Count, func(p *output.Layout) {
			for _, finding := range r.Records {
				p.Document(finding)
			}
		})
	}
	if r.Records != nil && r.Count < r.Total {
		p.Linef("Showing %d of %d findings.", r.Count, r.Total)
	}
	if r.Acceptance != nil {
		r.Acceptance.renderText(p)
	}
}

func (s ReportScope) renderText(p *output.Layout) {
	if s.All {
		p.Fields(output.Field("Scope", "Whole tree"))
		return
	}
	if s.RootCount != nil {
		p.Fields(output.Field("Selected records", *s.RootCount))
	} else {
		p.Section("Selected records", len(s.Roots), func(p *output.Layout) {
			for _, r := range s.Roots {
				p.Line(r.TextLabel(), r.Label)
			}
		})
	}
}

func (a AcceptanceSummary) renderText(p *output.Layout) {
	p.Fields(output.Field("Acceptance entries", a.Entries), output.Field("Accepted findings", a.Accepted),
		output.Field("Reopened findings", a.Reopened), output.Field("Show accepted findings", a.AcceptedShown))
	if len(a.Stale) > 0 {
		p.Section("Stale acceptances", len(a.Stale), func(p *output.Layout) {
			for _, entry := range a.Stale {
				p.Line(entry.ID, string(entry.Rule), entry.Reason)
			}
		})
	}
}

func (f AuditFinding) RenderText(p *output.Layout) {
	p.Line(string(f.Rule), f.ID)
	p.Indent(func(p *output.Layout) {
		p.Section("Records", len(f.Records), func(p *output.Layout) {
			for _, record := range f.Records {
				p.Line(record.TextLabel(), record.Label, record.Path)
			}
		})
		f.renderDetails(p)
		if f.Acceptance != nil {
			p.Fields(output.Field("Disposition", f.Acceptance.Status), output.Field("Reason", f.Acceptance.Reason))
		}
		p.Fields(output.Field("Next step", f.Suggestion))
	})
}

func (f AuditFinding) renderDetails(p *output.Layout) {
	d := f.Details
	p.Fields(output.Field("Name", d.Str("name")), output.Field("Description", d.Str("description")),
		output.Field("Date", d.Str("date")), output.Field("Locator", d.Str("page")),
		output.Field("File", d.Str("path")), output.Field("Basis", d.Str("basis")),
		output.Field("Excerpt", d.Str("excerpt")))
	switch f.Rule {
	case RuleCitationImageReference:
		urls, _ := d["urls"].([]string)
		p.Lines("Image URLs", urls)
	case RuleMediaMetadataReview:
		renderMediaMetadata(p, d)
	case RuleMediaTranscriptionReview:
		renderTranscription(p, d)
	case RuleNoteImportDate:
		renderDateOwners(p, d)
	case RuleNoteTypeVariant:
		renderTypeSpellings(p, d)
	case RulePersonNameEmbedded:
		renderNameFields(p, d.Obj("fields"))
	case RuleFamilyEventLinkRepeated:
		event, _ := d["event"].(RecordLabel)
		p.Fields(output.Field("Event", event.GrampsID), output.Field("Event handle", d.Str("event_handle")))
	case RuleFamilyEventLinkMultiple:
		event, _ := d["event"].(RecordLabel)
		roles, _ := d["roles"].([]string)
		p.Fields(output.Field("Event", event.GrampsID), output.Field("Event handle", d.Str("event_handle")), output.Field("Roles", strings.Join(roles, ", ")))
	case RuleEventVitalRepeated:
		renderVitalClaims(p, d)
	case RuleEventAgeConflict:
		computed := fmt.Sprint(d["minimum_age"])
		if maximum := fmt.Sprint(d["maximum_age"]); maximum != computed {
			computed = fmt.Sprintf("%s–%s", computed, maximum)
		}
		p.Fields(output.Field("Recorded age (years)", d["reported_age"]), output.Field("Possible age (years)", computed),
			output.Field("Birth date", d.Str("birth_date")), output.Field("Event date", d.Str("event_date")))
	}
	if tasks := resource.List(d["task_description_for"]); len(tasks) > 0 {
		p.Section("Tasks", len(tasks), func(p *output.Layout) {
			for _, task := range tasks {
				p.Line(task.Str("gramps_id"), task.Str("title"), task.Str("status"))
			}
		})
	}
}

func renderMediaMetadata(p *output.Layout, details resource.Object) {
	missing, _ := details["missing"].([]string)
	hints, _ := details["title_year_hints"].([]string)
	p.Fields(output.Field("Title", details.Str("title")), output.Field("Media date", details.Str("native_date")),
		output.Field("Represented record date", details.Str("represented_record_date")),
		output.Field("Years in title", strings.Join(hints, ", ")),
		output.Field("Missing", strings.ReplaceAll(strings.Join(missing, ", "), "_", " ")))
}

func renderTranscription(p *output.Layout, details resource.Object) {
	p.Fields(output.Field("Transcription status", strings.ReplaceAll(details.Str("status"), "_", " ")))
	notes, _ := details["text_notes"].([]transcriptionNote)
	p.Section("Text notes", len(notes), func(p *output.Layout) {
		for _, note := range notes {
			status := "unchecked"
			if note.DeclaredChecked {
				status = "declared checked"
			}
			p.Line(note.TextLabel(), note.Label, "("+status+")")
		}
	})
}

func renderDateOwners(p *output.Layout, details resource.Object) {
	p.Fields(output.Field("Date comparison", strings.ReplaceAll(details.Str("relation"), "_", " ")))
	owners, _ := details["owners"].([]dateOwner)
	p.Section("Owners", len(owners), func(p *output.Layout) {
		for _, owner := range owners {
			date := ""
			if owner.Date != nil {
				date = *owner.Date
			}
			p.Line(owner.TextLabel(), date)
		}
	})
}

func renderTypeSpellings(p *output.Layout, details resource.Object) {
	counts, examples := details.Obj("counts"), details.Obj("examples")
	p.Section("Spellings", len(counts), func(p *output.Layout) {
		rows := make([][]string, 0, len(counts))
		for _, spelling := range slices.Sorted(maps.Keys(counts)) {
			ids, _ := examples[spelling].([]string)
			rows = append(rows, []string{spelling, output.ServerValue("count", counts[spelling]), strings.Join(ids, ", ")})
		}
		p.Table([]string{"Spelling", "Count", "Examples"}, rows)
	})
}

func renderNameFields(p *output.Layout, values resource.Object) {
	fields := make([]output.Pair, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		fields = append(fields, output.Field(output.ServerLabel(name), values.Str(name)))
	}
	p.Fields(fields...)
}

func renderVitalClaims(p *output.Layout, details resource.Object) {
	events := resource.List(details["events"])
	p.Section(details.Str("type")+" claims", len(events), func(p *output.Layout) {
		rows := make([][]string, 0, len(events))
		for _, event := range events {
			selection := ""
			if event["selected"] == true {
				selection = "primary"
			}
			rows = append(rows, []string{event.Str("gramps_id"), event.Str("date"), event.Str("description"), selection})
		}
		p.Table([]string{"ID", "Date", "Description", "Selection"}, rows)
	})
}

func (r AcceptResult) RenderText(p *output.Layout) {
	p.Fields(output.Field("Acceptance file", r.File), output.Field("Entries", r.Entries), output.Field("Transaction", r.Transaction))
	p.Lines("Added", r.Added)
	p.Lines("Updated", r.Updated)
}
