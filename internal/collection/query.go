package collection

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/identity"
)

type PeopleOptions struct {
	Search               string
	BirthYear, DeathYear int
	Page, PageSize       int
	All, Full            bool
}

func (o PeopleOptions) Validate() error {
	if o.All && o.Page != 1 {
		return fmt.Errorf("--all starts at page 1; do not combine it with another --page")
	}
	if o.BirthYear < 0 || o.DeathYear < 0 {
		return fmt.Errorf("year filters cannot be negative")
	}
	return nil
}

type PeoplePage struct {
	Records  []any `json:"records"`
	Count    int   `json:"count"`
	Total    int   `json:"total"`
	Complete bool  `json:"complete"`
	Page     *int  `json:"page"`
	PageSize int   `json:"page_size"`
	NextPage *int  `json:"next_page"`
}

func (s *Snapshot) People(ctx context.Context, o PeopleOptions) (PeoplePage, error) {
	if err := o.Validate(); err != nil {
		return PeoplePage{}, err
	}
	people := []*Record{}
	// Search compares the keys matching uses, so composed and decomposed
	// accents and repeated spaces agree.
	search := identity.IdentityText(o.Search)
	for i := range s.Records {
		if err := ctx.Err(); err != nil {
			return PeoplePage{}, err
		}
		r := &s.Records[i]
		if r.Kind != "person" {
			continue
		}
		matchedName := search == "" || strings.Contains(identity.IdentityText(r.Label), search)
		for _, name := range s.Names(r.Ref) {
			if strings.Contains(identity.IdentityText(name.Label+" "+name.Name.Nickname), search) {
				matchedName = true
			}
		}
		vitals := s.Vitals(r)
		year := func(kind string, filter int) bool {
			return filter == 0 || vitals[kind] != nil && vitals[kind].Date.Year() == filter
		}
		matchedBirth, matchedDeath := year("birth", o.BirthYear), year("death", o.DeathYear)
		if matchedName && matchedBirth && matchedDeath {
			people = append(people, r)
		}
	}
	total := len(people)
	result := PeoplePage{Records: []any{}, Total: total, PageSize: o.PageSize}
	start, count := 0, total
	if !o.All {
		start = total
		if o.Page-1 <= total/o.PageSize {
			start = min((o.Page-1)*o.PageSize, total)
		}
		count = min(o.PageSize, total-start)
		result.Page = &o.Page
		if start+count < total {
			next := o.Page + 1
			result.NextPage = &next
		}
	}
	for _, person := range people[start : start+count] {
		if o.Full {
			result.Records = append(result.Records, *person)
		} else {
			result.Records = append(result.Records, s.PersonSummary(person))
		}
	}
	result.Count, result.Complete = count, o.All || count == total
	return result, nil
}

// Vitals returns a person's dated birth and death events: the primary event
// of each type, otherwise the first. Filters, summaries and matching all read
// these dates.
// Explicit non-Primary roles describe participation in someone else's event.
func (s *Snapshot) Vitals(r *Record) map[string]*Record {
	vitals := map[string]*Record{}
	for _, l := range s.Outgoing(r.Ref) {
		if role := l.EventRole(); l.Kind != "event" || role != "Primary" {
			continue
		}
		event, err := s.Get(l.To)
		if err != nil || event.Date == nil {
			continue
		}
		key := VitalKind(event.Label)
		if key != "birth" && key != "death" {
			continue
		}
		if _, exists := vitals[key]; !exists || l.PreferredVital() {
			vitals[key] = event
		}
	}
	return vitals
}

// PersonSummary names a person in a file, with the dates of their birth and death when they have them.
type PersonSummary struct {
	Ref    string `json:"ref"`
	Name   string `json:"name"`
	Gender string `json:"gender"`
	Birth  *Date  `json:"birth,omitempty"`
	Death  *Date  `json:"death,omitempty"`
}

func (s *Snapshot) PersonSummary(r *Record) PersonSummary {
	summary := PersonSummary{Ref: r.Ref, Name: r.Label, Gender: r.Person.Gender}
	vitals := s.Vitals(r)
	if birth := vitals["birth"]; birth != nil {
		summary.Birth = birth.Date
	}
	if death := vitals["death"]; death != nil {
		summary.Death = death.Date
	}
	return summary
}

// saved is the summary as a bundle boundary stores it.
func (p PersonSummary) saved() map[string]any {
	saved := map[string]any{"ref": p.Ref, "name": p.Name, "gender": p.Gender}
	if p.Birth != nil {
		saved["birth"] = p.Birth
	}
	if p.Death != nil {
		saved["death"] = p.Death
	}
	return saved
}

type ShowOptions struct {
	Include []string
	Raw     bool
}

var ShowSections = []string{"families", "events", "evidence", "media", "urls"}

// PersonView is a person in a file: their summary, names, external identities and literal evidence, the requested sections, and the file's completeness and diagnostics.
type PersonView struct {
	Person     PersonSummary  `json:"person"`
	Names      []NameView     `json:"names"`
	Identities []Identity     `json:"identities"`
	Evidence   []EvidenceText `json:"evidence"`
	Sections
	Events      []EventView  `json:"events,omitzero"`
	Families    []FamilyView `json:"families,omitzero"`
	Complete    bool         `json:"complete"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// Sections are the citations, media and URLs linked to a record, each present when requested.
type Sections struct {
	Citations []CitationView `json:"citations,omitzero"`
	Media     []MediaView    `json:"media,omitzero"`
	URLs      []Record       `json:"urls,omitzero"`
}

// NameView is one of a person's names with its parts and native row.
type NameView struct {
	Ref     string `json:"ref"`
	Name    string `json:"name"`
	Private bool   `json:"private"`
	Parts   *Name  `json:"parts"`
	Raw     Row    `json:"raw"`
	Sections
}

// EventView is an event with its date, description, literal evidence, and the places, sites and witnesses linked to it.
type EventView struct {
	Ref       string         `json:"ref"`
	Type      string         `json:"type"`
	Date      *Date          `json:"date"`
	Details   string         `json:"details"`
	Evidence  []EvidenceText `json:"evidence"`
	Places    []Record       `json:"places"`
	Sites     []Record       `json:"sites"`
	Witnesses []Record       `json:"witnesses"`
	Sections
}

// FamilyView is a family the person belongs to, as parent or child, with its members and native row.
type FamilyView struct {
	Ref        string         `json:"ref"`
	Membership string         `json:"membership"`
	Members    []FamilyMember `json:"members"`
	Raw        Row            `json:"raw"`
	Sections
	Events []EventView `json:"events,omitzero"`
}

// FamilyMember is a family's parent or child and the link that names them.
type FamilyMember struct {
	Person   PersonSummary `json:"person"`
	Role     string        `json:"role"`
	Metadata Link          `json:"metadata"`
}

// CitationView is a citation, the link to it and its sources.
type CitationView struct {
	Citation Record       `json:"citation"`
	Metadata Link         `json:"metadata"`
	Sources  []SourceView `json:"sources"`
	Sections
}

// SourceView is a cited source.
type SourceView struct {
	Source Record `json:"source"`
	Sections
}

// MediaView is a media record, the link attaching it and its file when the media root was read.
type MediaView struct {
	Record     Record     `json:"record"`
	Attachment Link       `json:"attachment"`
	File       *MediaFile `json:"file,omitempty"`
}

func (s *Snapshot) Show(ctx context.Context, ref string, o ShowOptions) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	person, err := s.showPerson(ref)
	if err != nil {
		return nil, err
	}
	if o.Raw {
		return *person, nil
	}
	view := PersonView{Person: s.PersonSummary(person), Names: s.showNames(ref, o), Identities: person.Identities, Evidence: person.Evidence,
		Sections: s.sections(ref, o, "evidence", "media", "urls"), Complete: s.Complete, Diagnostics: s.Diagnostics}
	if o.wants("events") {
		if view.Events, err = s.showEvents(ctx, ref, o); err != nil {
			return nil, err
		}
	}
	if o.wants("families") {
		if view.Families, err = s.showFamilies(ctx, ref, o); err != nil {
			return nil, err
		}
	}
	return view, nil
}

func (o ShowOptions) wants(section string) bool { return slices.Contains(o.Include, section) }

// showPerson finds the shown person, suggesting the person reference a bare
// identifier names.
func (s *Snapshot) showPerson(ref string) (*Record, error) {
	person, err := s.Get(ref)
	if err != nil {
		if !strings.Contains(ref, ":") {
			for _, candidate := range []string{"person:" + ref, "person:@" + strings.Trim(ref, "@") + "@"} {
				if record, found := s.Get(candidate); found == nil && record.Kind == "person" {
					return nil, fmt.Errorf("%w; use %s", err, candidate)
				}
			}
		}
		return nil, err
	}
	if person.Kind != "person" {
		return nil, fmt.Errorf("collection show requires a person reference, received %q", ref)
	}
	return person, nil
}

// sections reads whichever of a record's evidence, media and urls sections
// are requested.
func (s *Snapshot) sections(ref string, o ShowOptions, sections ...string) Sections {
	var linked Sections
	for _, section := range sections {
		if !o.wants(section) {
			continue
		}
		switch section {
		case "evidence":
			linked.Citations = s.evidence(ref, o)
		case "media":
			linked.Media = s.mediaView(ref)
		case "urls":
			linked.URLs = s.linkedRecords(ref, "url")
		}
	}
	return linked
}

func (s *Snapshot) showNames(ref string, o ShowOptions) []NameView {
	names := []NameView{}
	for _, r := range s.Names(ref) {
		names = append(names, NameView{Ref: r.Ref, Name: r.Label, Private: r.Private, Parts: r.Name, Raw: r.Raw, Sections: s.sections(r.Ref, o, "evidence", "media")})
	}
	return names
}

func (s *Snapshot) showEvents(ctx context.Context, ref string, o ShowOptions) ([]EventView, error) {
	events := []EventView{}
	for _, l := range s.Outgoing(ref) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if l.Kind != "event" {
			continue
		}
		if r, err := s.Get(l.To); err == nil {
			events = append(events, s.eventView(r, o))
		}
	}
	return events, nil
}

// familyRole reports whether a family's link names a parent or child member.
func familyRole(kind string) bool {
	return kind == "father" || kind == "mother" || kind == "child"
}

func (s *Snapshot) showFamilies(ctx context.Context, ref string, o ShowOptions) ([]FamilyView, error) {
	families := []FamilyView{}
	seen := map[string]bool{}
	for _, membership := range s.Incoming(ref) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !familyRole(membership.Kind) || seen[membership.From] {
			continue
		}
		seen[membership.From] = true
		if family, err := s.Get(membership.From); err == nil {
			families = append(families, s.familyView(family, membership.Kind, o))
		}
	}
	return families, nil
}

func (s *Snapshot) familyView(family *Record, membership string, o ShowOptions) FamilyView {
	members := []FamilyMember{}
	for _, l := range s.Outgoing(family.Ref) {
		if !familyRole(l.Kind) {
			continue
		}
		if r, err := s.Get(l.To); err == nil {
			members = append(members, FamilyMember{Person: s.PersonSummary(r), Role: l.Kind, Metadata: l})
		}
	}
	item := FamilyView{Ref: family.Ref, Membership: membership, Members: members, Raw: family.Raw, Sections: s.sections(family.Ref, o, "evidence", "media")}
	if o.wants("events") {
		item.Events = []EventView{}
		for _, r := range s.linkedRecords(family.Ref, "event") {
			record, _ := s.Get(r.Ref)
			item.Events = append(item.Events, s.eventView(record, o))
		}
	}
	return item
}

func (s *Snapshot) linkedRecords(ref, kind string) []Record {
	records := []Record{}
	for _, l := range s.Outgoing(ref) {
		if l.Kind == kind {
			if r, err := s.Get(l.To); err == nil {
				records = append(records, *r)
			}
		}
	}
	return records
}
func (s *Snapshot) eventView(r *Record, o ShowOptions) EventView {
	return EventView{Ref: r.Ref, Type: r.Label, Date: r.Date, Details: r.Event.Description, Evidence: r.Evidence, Places: s.linkedRecords(r.Ref, "place"), Sites: s.linkedRecords(r.Ref, "site"), Witnesses: s.linkedRecords(r.Ref, "witness"),
		Sections: s.sections(r.Ref, o, "evidence", "media", "urls")}
}
func (s *Snapshot) evidence(ref string, o ShowOptions) []CitationView {
	items := []CitationView{}
	for _, l := range s.Outgoing(ref) {
		if l.Kind != "citation" {
			continue
		}
		r, err := s.Get(l.To)
		if err != nil {
			continue
		}
		sources := []SourceView{}
		for _, source := range s.linkedRecords(r.Ref, "source") {
			sources = append(sources, SourceView{Source: source, Sections: s.sections(source.Ref, o, "media", "urls")})
		}
		items = append(items, CitationView{Citation: *r, Metadata: l, Sources: sources, Sections: s.sections(r.Ref, o, "media", "urls")})
	}
	return items
}
func (s *Snapshot) mediaView(ref string) []MediaView {
	items := []MediaView{}
	for _, l := range s.Outgoing(ref) {
		if l.Kind != "media" {
			continue
		}
		r, err := s.Get(l.To)
		if err != nil {
			continue
		}
		item := MediaView{Record: *r, Attachment: l}
		if m, ok := s.MediaFile(r.Ref); ok {
			item.File = &m
		}
		items = append(items, item)
	}
	return items
}
