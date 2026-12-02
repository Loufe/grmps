package research

import (
	"io"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (v RecordView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	v.writeIdentity(p)
	v.writeRelationships(p)
	v.writeEvidence(p)
	return p.Err()
}

func (v RecordView) writeIdentity(p *output.Layout) {
	s := v.Summary
	p.Line(s.Str("gramps_id"), recordTitle(s, v.kind.Singular))
	p.Fields(output.Field("Private", privateLabel(s["private"])))
	switch v.kind {
	case resource.Events:
		p.Fields(output.Field("Date", s.Str("date")), output.Field("Place", placeLabel(s["place"])))
	case resource.Places:
		placeFields(p, s)
	case resource.Citations:
		p.Fields(output.Field("Date", s.Str("date")), output.Field("Confidence", s.Str("confidence")), output.Field("Source", s.Str("source")))
		if source, ok := s["source"].(*SourceView); ok && source != nil {
			p.Line("Source:")
			p.Indent(func(p *output.Layout) { p.Document(*source) })
		}
	case resource.Media:
		mediaFields(p, s)
	}
	writeOriginalURLs(p, originalURLs(s))
}

func placeFields(p *output.Layout, s resource.Object) {
	name := s.Obj("local_name")
	local := joined(", ", name.Str("value"), name.Str("lang"), output.Date(name.Obj("date")))
	if s.Str("name") == local {
		local = ""
	}
	p.Fields(output.Field("Type", nativecode.TypeName(s["type"])), output.Field("Local name", local),
		output.Field("Latitude", s.Str("latitude")), output.Field("Longitude", s.Str("longitude")))
	if names := resource.List(s["alternate_names"]); len(names) > 0 {
		rowsOf(p, "Alternate names", names, []string{"Name", "Language", "Date"}, func(n resource.Object) []string {
			return []string{n.Str("value"), n.Str("lang"), output.Date(n.Obj("date"))}
		})
	}
	if locations := resource.List(s["alternate_locations"]); len(locations) > 0 {
		locationRows(p, "Alternate locations", locations)
	}
	repositoryURLs(p, resource.List(s["urls"]))
}

func mediaFields(p *output.Layout, s resource.Object) {
	p.Fields(output.Field("Date", s.Str("date")), output.Field("Path", s.Str("path")), output.Field("Media type", s.Str("mime")),
		output.Field("Original filename", s.Str("original_filename")))
}

func (v RecordView) writeRelationships(p *output.Layout) {
	if v.Parents != nil {
		v.Parents.RenderText(p, "Parents", moreLinks, []string{"ID", "Name", "Role"}, func(parent FamilyParent) []string {
			return []string{parent.Person.Str("gramps_id"), parent.Person.Str("name"), parent.Role}
		})
	}
	if v.Children != nil {
		childReferences(p, *v.Children)
	}
	if v.Events != nil {
		eventReferences(p, *v.Events)
	}
	if v.Hierarchy != nil {
		p.Document(*v.Hierarchy)
	}
	referrers(p, "Participants", v.Participants)
	referrers(p, "Referenced by", v.ReferencedBy)
	if v.ReferencedBy != v.Owners {
		referrers(p, "Media owners", v.Owners)
	}
}

func (v RecordView) writeEvidence(p *output.Layout) {
	if v.Attributes != nil {
		attributes(p, *v.Attributes)
	}
	if v.Evidence != nil {
		evidenceText(p, *v.Evidence, "Evidence")
	}
	if v.Notes != nil {
		resource.NoteExcerpts(p, *v.Notes, moreLinks)
	}
	if v.Media != nil {
		mediaLinks(p, *v.Media)
	}
	if v.Provenance != nil {
		evidenceText(p, resource.CompleteListing(v.Provenance), "Provenance")
	}
}

func attributes(p *output.Layout, listing resource.Listing[AttributeView]) {
	listing.RenderText(p, "Attributes", moreLinks, []string{"Type", "Value"}, func(attr AttributeView) []string {
		return []string{resource.AttributeType(attr.Attribute), attr.Attribute.Str("value")}
	})
	for _, attr := range listing.Records {
		annotationDetails(p, resource.AttributeType(attr.Attribute), attr.Annotations)
	}
}

func mediaLinks(p *output.Layout, listing resource.Listing[MediaLink]) {
	listing.RenderText(p, "Media", moreLinks, []string{"ID", "Title", "Date", "Path"}, func(link MediaLink) []string {
		return []string{link.Media.Str("gramps_id"), link.Media.Str("desc"), link.Media.Str("date"), link.Media.Str("path")}
	})
	for _, link := range listing.Records {
		if len(link.Attributes) == 0 && !hasAnnotations(link.Annotations) {
			continue
		}
		p.Indent(func(p *output.Layout) {
			p.Linef("Media %s:", link.Media.Str("gramps_id"))
			p.Indent(func(p *output.Layout) {
				if len(link.Attributes) > 0 {
					attributes(p, resource.CompleteListing(link.Attributes))
				}
				writeAnnotations(p, link.Annotations)
			})
		})
	}
}

func referrers(p *output.Layout, label string, listing *resource.Listing[Referrer]) {
	if listing == nil {
		return
	}
	listing.RenderText(p, label, moreLinks, []string{"ID", "Record", "Type", "References", "Event roles"}, referrerRow)
	for _, owner := range listing.Records {
		if owner.hasDetails() {
			p.Indent(func(p *output.Layout) {
				p.Linef("%s %s:", owner.Type, owner.Owner.Str("gramps_id"))
				p.Indent(func(p *output.Layout) { owner.writeDetails(p) })
			})
		}
	}
}

func referrerRow(owner Referrer) []string {
	var roles []string
	for _, ref := range owner.References {
		if role := ref.eventRole(); role != "" {
			roles = append(roles, role)
		}
	}
	return []string{owner.Owner.Str("gramps_id"), recordTitle(owner.Owner, owner.Type), owner.Type, strconv.Itoa(len(owner.References)), joined(", ", roles...)}
}

func (ref ReferenceLink) eventRole() string {
	metadata, _ := ref.Metadata.(map[string]any)
	return nativecode.EventRole(metadata["role"])
}

func (owner Referrer) hasDetails() bool {
	return owner.Source != nil || len(owner.Parents) > 0 || owner.hasLinkDetails()
}

func (owner Referrer) hasLinkDetails() bool {
	if len(owner.References) > 1 {
		return true
	}
	for _, ref := range owner.References {
		if len(ref.Attributes) > 0 || hasAnnotations(ref.Annotations) {
			return true
		}
	}
	return false
}

func (owner Referrer) writeDetails(p *output.Layout) {
	if owner.Source != nil {
		p.Document(*owner.Source)
	}
	if len(owner.Parents) > 0 {
		rowsOf(p, "Parents", owner.Parents, []string{"ID", "Name"}, func(person resource.Object) []string {
			return []string{person.Str("gramps_id"), person.Str("name")}
		})
	}
	if owner.hasLinkDetails() {
		p.Section("Links", len(owner.References), func(p *output.Layout) {
			for i, ref := range owner.References {
				p.Linef("%d. %s", i+1, ref.label())
				p.Indent(func(p *output.Layout) {
					if len(ref.Attributes) > 0 {
						attributes(p, resource.CompleteListing(ref.Attributes))
					}
					writeAnnotations(p, ref.Annotations)
				})
			}
		})
	}
}

// label names the kind of link using its context on the owner.
func (ref ReferenceLink) label() string {
	if role := ref.eventRole(); role != "" {
		return role
	}
	field := ref.Path
	if end := strings.IndexAny(field, "[."); end >= 0 {
		field = field[:end]
	}
	switch field {
	case "primary_name":
		return "Primary name"
	case "alternate_names":
		return "Alternate name"
	case "attribute_list":
		return "Attribute"
	case "address_list":
		return "Address"
	case "media_list":
		return "Media"
	case "event_ref_list":
		return "Event participation"
	case "child_ref_list":
		return "Child relationship"
	default:
		return "Record reference"
	}
}
