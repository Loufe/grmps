package endpoint

import (
	"cmp"
	"fmt"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (r KinshipReport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(resource.PersonLabel(r.First), "↔", resource.PersonLabel(r.Second))
	closest := r.Closest.Str("relationship_string")
	switch {
	case r.SamePerson:
		closest = "Same person"
	case !r.Found:
		closest = fmt.Sprintf("None found within %d generations", r.Depth)
	}
	p.Fields(output.Field("Closest relationship", closest), output.Field("Generations searched", r.Depth))
	if r.Relationships != nil {
		p.Section("Relationships", len(r.Relationships), func(p *output.Layout) {
			for _, relationship := range r.Relationships {
				p.Line(relationship.Str("relationship_string"))
			}
		})
	}
	if r.CommonAncestors != nil {
		p.Section("Common ancestors", len(r.CommonAncestors), func(p *output.Layout) {
			for _, person := range r.CommonAncestors {
				p.Line(resource.PersonLabel(person))
			}
		})
	}
	return p.Err()
}

func (r NativeTimelineView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	kind, _ := resource.Find(r.AnchorType)
	anchor := kind.Summary().Of(r.Anchor)
	if kind == resource.People {
		anchor = resource.PersonSummary(r.Anchor)
	}
	p.Line(anchor.Str("gramps_id"), cmp.Or(anchor.Str("name"), anchor.Str("title"), r.AnchorType))
	p.Fields(output.Field("Date range", r.Dates))
	r.RenderText(p, "Events", "increase or remove --limit",
		[]string{"ID", "Event", "Date", "Place", "Person", "Age", "Category", "Description"}, nativeTimelineRow)
	return p.Err()
}

func nativeTimelineRow(e resource.Object) []string {
	person, place := e.Obj("person"), e.Obj("place")
	name := cmp.Or(person.Str("name_display"), person.Str("name"))
	who := strings.TrimSpace(strings.Join([]string{person.Str("gramps_id"), name}, " "))
	if relationship := person.Str("relationship"); relationship != "" {
		if who == "" {
			who = relationship
		} else {
			who += " (" + relationship + ")"
		}
	}
	where := strings.TrimSpace(place.Str("gramps_id") + " " + cmp.Or(place.Str("name"), place.Str("title")))
	return []string{e.Str("gramps_id"), cmp.Or(e.Str("label"), e.Str("type")),
		cmp.Or(e.Str("date"), output.Date(e.Obj("date"))), where, who,
		cmp.Or(e.Str("age"), person.Str("age")), e.Str("category"), e.Str("description")}
}

func (c Calculation) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if c.Person != nil {
		p.Line(resource.PersonLabel(c.Person))
	} else {
		for _, event := range []resource.Object{c.From, c.To} {
			p.Line(event.Str("gramps_id"), event.Str("type"), output.Date(event.Obj("date")))
		}
	}
	p.Line(output.ServerLabel(c.Calculation) + ":")
	p.Indent(func(p *output.Layout) { p.Document(c.Result) })
	return p.Err()
}

func (r FactsReport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if r.Anchor != nil {
		p.Line(resource.PersonLabel(r.Anchor))
	}
	p.Fields(output.Field("Rank", r.Rank))
	p.Section("Facts", r.Count, func(p *output.Layout) {
		for _, fact := range r.Facts {
			p.Document(fact)
		}
	})
	return p.Err()
}

func (l AnniversaryList) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Anniversary dates", l.Dates), output.Field("As of", l.AsOf), output.Field("Time zone", l.Timezone))
	entries := l.Anniversaries
	if entries == nil {
		entries = make([]Anniversary, len(l.Records))
		for i, record := range l.Records {
			entries[i] = Anniversary{Record: record}
		}
	}
	list := resource.ListingOf(entries, l.Total, l.Complete)
	list.RenderText(p, "Anniversaries", "increase --limit", []string{"ID", "Event", "Date", "Years since"}, func(a Anniversary) []string {
		years := ""
		if a.YearsSince != nil {
			years = fmt.Sprint(*a.YearsSince)
		}
		return []string{a.Record.Str("gramps_id"), a.Record.Str("type"),
			cmp.Or(a.Record.Str("date"), output.Date(a.Record.Obj("date"))), years}
	})
	return p.Err()
}

func (f AnniversaryFeed) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Tree", f.Tree), output.Field("Content type", f.MIME), output.Field("Bytes", f.Bytes))
	return p.Err()
}
