package importplan

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func (p *planner) reusedEventDetails(ctx context.Context, r collection.Record, match *Match) error {
	// Reusing an event preserves its manually edited description. Retain the
	// incoming literal Details as evidence instead when the source content changes.
	// Unchanged exports retain outside note edits and removals; owner/content
	// matching deduplicates changed exports.
	if r.Kind == "event" && match != nil && match.Action == ActionExisting {
		if details := r.Event.Description; details != "" && details != match.Snapshot.Str("description") {
			input := resource.Object{"type": resource.SourceTextNoteType, "text": resource.Object{"string": "Source event details:\n" + details}, "private": r.Private || match.Snapshot["private"] == true}
			if err := p.addOwnedNote(ctx, r.Ref, "", input); err != nil {
				return err
			}
		}
	}
	return nil
}

// A reused media record keeps its researched title; the differing incoming
// caption is evidence about that one document.
func incomingLabelEvidence(r collection.Record, match *Match) []string {
	if match != nil && match.Action == ActionExisting && r.Kind == "media" && r.Label != "" && r.Label != match.Snapshot.Str("desc") {
		return []string{"Incoming media label: " + r.Label}
	}
	return nil
}

func literalRecordEvidence(r collection.Record, match *Match) []string {
	text := []string{}
	// The native citation page already holds the PAGE label and field.
	if r.Kind == "citation" && r.Label != "" && r.Label != citationPage(r) {
		text = append(text, r.Label)
	}
	for _, evidence := range r.Evidence {
		text = append(text, evidence.Label+":\n"+evidence.Text)
	}
	fields := []string{}
	for _, f := range r.Fields {
		// Native fields already hold a citation page and a source abbreviation.
		if f.Value != "" && (r.Kind != "citation" || !strings.EqualFold(f.Name, "page")) && (r.Kind != "source" || !strings.EqualFold(f.Name, "abbreviation")) {
			fields = append(fields, f.Name+": "+f.Value)
		}
	}
	if len(fields) > 0 {
		text = append(text, "Source fields:\n"+strings.Join(fields, "\n"))
	}
	if r.Date != nil && r.Date.Raw != "" && r.Date.Kind != collection.DateKindEmpty && dateLost(r, match) {
		text = append(text, collection.OriginalDatePrefix+r.Date.Raw)
	}
	return text
}

// reusedShared reports a reused place, source or repository. Every record citing
// it shares it, and the reviewed mapping chose it, so its incoming label, fields
// and template stay in the bundle rather than becoming notes.
func (p *planner) reusedShared(r collection.Record) bool {
	match := p.matches[r.Ref]
	return match != nil && match.Action == ActionExisting && slices.Contains([]string{"place", "source", "repository"}, r.Kind)
}

func (p *planner) attachTemplate(ctx context.Context, l collection.Link, owner, r collection.Record) error {
	if p.reusedShared(owner) {
		return nil
	}
	text := r.Label
	for _, evidence := range r.Evidence {
		text += "\n" + evidence.Label + ": " + evidence.Text
	}
	return p.addOwnedNote(ctx, l.From, "", resource.Object{"type": resource.SourceTextNoteType, "text": resource.Object{"string": text}, "private": owner.Private})
}

func (p *planner) attachURL(ctx context.Context, l collection.Link, owner, r collection.Record) error {
	if owner.Kind == "name" {
		p.issue("url_owner", l.To, "name-owned URL retained in bundle; no native Gramps name URL attachment")
		return nil
	}
	text := r.URL.Path
	if text == "" {
		return nil
	}
	// Evidence URLs are represented as source attributes or native person/place
	// URLs, using descriptive labels rather than exporting native IDs.
	if owner.Kind == "person" || owner.Kind == "place" || owner.Kind == "repository" {
		kind := r.URL.Type
		if kind == "" {
			kind = "Web Home"
		}
		item := resource.Object{"path": text, "desc": r.Label, "type": kind, "private": r.Private}
		p.operations = append(p.operations, planmodel.Operation{Type: owner.Kind, Ref: p.aliases[l.From], URLs: []resource.Object{item}})
	} else {
		if owner.Kind == "note" {
			p.issue("note_owner", l.To, "note-owned URL retained in bundle; Gramps notes cannot own other notes")
			return nil
		}
		return p.addOwnedNote(ctx, l.From, "", resource.Object{"type": resource.SourceTextNoteType, "text": resource.Object{"string": r.Label + "\n" + text}, "private": owner.Private || r.Private})
	}
	return nil
}

func (p *planner) attachRepository(ctx context.Context, l collection.Link, owner, r collection.Record) error {
	if owner.Kind != "source" || r.Kind != "repository" {
		p.issue("repository_owner", l.To, "unsupported repository association from "+l.From+" retained in bundle")
		return nil
	}
	if l.Repository != nil && l.Repository.Details != "" {
		return p.addOwnedNote(ctx, l.From, "", resource.Object{"type": resource.SourceTextNoteType, "text": resource.Object{"string": "Repository: " + r.Label + "\nDetails:\n" + l.Repository.Details}, "private": owner.Private || linkPrivate(l)})
	}
	return nil
}

func (p *planner) attachCitation(ctx context.Context, l collection.Link, owner, r collection.Record, target, subject string) error {
	if owner.Kind == "note" {
		p.issue("citation_owner", l.To, "Gramps notes cannot hold citation references; retained in bundle")
		return nil
	}
	if owner.Kind != "name" {
		p.operations = append(p.operations, planmodel.Operation{Type: "citation", Ref: target, To: []string{subject}})
	}
	if l.Citation != nil && l.Citation.Quality != 0 {
		return p.addOwnedNote(ctx, l.To, "", resource.Object{"type": resource.SourceTextNoteType, "text": resource.Object{"string": l.Citation.QualityLabel + ": " + strconv.FormatInt(l.Citation.Quality, 10) + " (source assessment retained; not converted to Gramps confidence)"}, "private": r.Private})
	}
	return nil
}

func (p *planner) attachEvent(l collection.Link, owner, r collection.Record, target, subject string) {
	if owner.Kind != "person" && owner.Kind != "family" {
		p.issue("event_owner", l.To, "unsupported event owner "+owner.Kind)
		return
	}
	// A previously imported association may have been deliberately
	// demoted or qualified outside the source. Reuse that native reference
	// instead of appending a fresh Primary role over the manual decision.
	if p.matches[l.From].Action == ActionExisting && p.matches[l.To].Action == ActionExisting {
		_, previousCount := nativeLink(p.previousSnapshots[l.From], "event_ref_list", p.matches[l.To].Ref, "")
		_, currentCount := nativeLink(p.matches[l.From].Snapshot, "event_ref_list", p.matches[l.To].Ref, "")
		if previousCount > 0 || currentCount > 0 {
			return
		}
	}
	input := resource.Object{"role": l.EventRole()}
	if l.Private != nil {
		input["private"] = *l.Private
	}
	link := planmodel.EventLinkInput{To: subject, Input: input}
	op := planmodel.Operation{Type: "event", Ref: target}
	if p.retainedUnset[l.From][collection.VitalKind(r.Label)] {
		link.Input["role"] = "Unknown"
	}
	if owner.Kind == "person" {
		for _, primary := range []string{"birth", "death"} {
			if p.primaryEvents[l.From][primary] == l.To {
				link.Primary = primary
			}
		}
	}
	op.EventLinks = []planmodel.EventLinkInput{link}
	p.operations = append(p.operations, op)
}

func (p *planner) attachMedia(l collection.Link, owner collection.Record, target, subject string) {
	if owner.Kind == "name" {
		p.issue("media_owner", l.To, "name-owned media has no native Gramps attachment; retained in bundle")
		return
	}
	if p.retainMediaReference(l) {
		return
	}
	input := resource.Object{"private": linkPrivate(l)}
	if l.Media != nil && l.Media.Region != nil {
		region := l.Media.Region
		input["rect"] = []any{region.Left, region.Top, region.Right, region.Bottom}
	}
	p.operations = append(p.operations, planmodel.Operation{Type: "media", Ref: target, MediaLinks: []planmodel.MediaLinkInput{{To: subject, Input: input}}})
}

func (p *planner) attachNote(l collection.Link, owner collection.Record, target, subject string) {
	if owner.Kind == "name" {
		return
	}
	if owner.Kind == "note" {
		p.issue("note_owner", l.To, "nested note association retained in bundle")
		return
	}
	p.operations = append(p.operations, planmodel.Operation{Type: "note", Ref: target, To: []string{subject}})
}
