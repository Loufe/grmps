package importplan

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/resource"
)

type personHints struct {
	names  []personName
	places []string
	years  map[string]int
	dates  map[string]string
	sex    string
}

func hintsForPerson(s *collection.Snapshot, r collection.Record) personHints {
	gender, _ := sourceGender(r)
	hints := personHints{names: []personName{{display: r.Label, exact: normalized(r.Label), loose: looseName(r.Label)}}, years: map[string]int{}, dates: map[string]string{}, sex: nativecode.GenderNames[gender]}
	// The collection's vital dates, as its filters and person summaries use them.
	for kind, event := range s.Vitals(&r) {
		date, _, _ := convertDate(event.Date)
		hints.dates[kind], hints.years[kind] = dates.DateText(date), dates.Year(date)
	}
	for _, name := range s.Names(r.Ref) {
		hints.names = append(hints.names, newPersonName(name.Name.Given, name.Name.Surname))
		if nick := name.Name.Nickname; nick != "" {
			hints.names = append(hints.names, newPersonName(nick, name.Name.Surname))
		}
	}
	for _, link := range s.Outgoing(r.Ref) {
		if link.Kind != "event" {
			continue
		}
		event, _ := s.Get(link.To)
		if event == nil {
			continue
		}
		for _, ref := range s.Outgoing(link.To) {
			if ref.Kind == "place" {
				place, _ := s.Get(ref.To)
				if place != nil {
					hints.places = append(hints.places, normalized(incomingPlaceName(*place)))
				}
			}
		}
	}
	return hints
}

// sourceGender converts a person's typed gender to a native gender code. A
// source gender with no Gramps equivalent is unknown and reports false.
func sourceGender(r collection.Record) (int, bool) {
	code := slices.Index(nativecode.GenderNames, r.Person.Gender)
	if code < 0 || r.Person.GenderUnmapped {
		return slices.Index(nativecode.GenderNames, "unknown"), false
	}
	return code, true
}

// sexConflict reports a known male/female disagreement; unknown never conflicts.
func sexConflict(a, b string) bool {
	known := func(sex string) bool { return sex == "male" || sex == "female" }
	return known(a) && known(b) && a != b
}

// yearTolerance bounds the vital-year gap that still counts as agreement and
// the birth-year gap for same-surname candidates.
const yearTolerance = 2

// surnameYearCandidates offers same-surname people born within a few years of
// an unresolved source person who has no name candidate. Their given names may
// be unrelated nicknames, translations or errors, so creating the person
// without review could duplicate them. Only those people's births are read.
func surnameYearCandidates(ctx context.Context, lookup *resource.Lookup, index *personNameIndex, mapping *Mapping, hints map[string]personHints, showOppositeSex bool) error {
	type surnameTarget struct {
		person                  resource.Object
		sourceName, matchedName string
	}
	possible := map[int][]surnameTarget{}
	births := []string{}
	for i, record := range mapping.Records {
		year := hints[record.Source].years["birth"]
		if record.Kind != "person" || record.Action != ActionUnresolved || len(record.Candidates) > 0 || year == 0 {
			continue
		}
		seen := map[string]bool{}
		for _, name := range hints[record.Source].names {
			for _, j := range index.surnames[name.surname] {
				target := index.names[j]
				if name.surname == "" || seen[target.person.Str("handle")] {
					continue
				}
				seen[target.person.Str("handle")] = true
				possible[i] = append(possible[i], surnameTarget{target.person, name.display, target.name.display})
				births = append(births, selectedEvent(target.person, "birth"))
			}
		}
	}
	if len(possible) == 0 {
		return nil
	}
	events, err := recordsForCandidates(ctx, lookup, resource.Events, births)
	if err != nil {
		return err
	}
	for i, targets := range possible {
		record := &mapping.Records[i]
		year := hints[record.Source].years["birth"]
		for _, target := range targets {
			born := dates.Year(events[selectedEvent(target.person, "birth")].Obj("date"))
			if born == 0 || max(born-year, year-born) > yearTolerance {
				continue
			}
			name := resource.NameText(target.person.Obj("primary_name"))
			if name == "" {
				continue
			}
			record.addCandidate(Candidate{Handle: target.person.Str("handle"), GrampsID: target.person.Str("gramps_id"), Name: name, Reasons: []string{"surname agrees"}, MatchedSourceName: target.sourceName, MatchedName: target.matchedName}, target.person, hints[record.Source].sex, showOppositeSex)
		}
	}
	return nil
}

// Read detail only for name candidates. Exact external identities already have
// fresh snapshots and need no candidate events, places or family scan.
func enrichCandidates(ctx context.Context, lookup *resource.Lookup, client *gramps.Client, mapping *Mapping, hints map[string]personHints, livePeople []resource.Object) error {
	people := make(map[string]resource.Object, len(livePeople))
	for _, person := range livePeople {
		people[person.Str("handle")] = person
	}
	candidates := map[string]bool{}
	eventHandles := []string{}
	for _, record := range mapping.Records {
		for _, candidate := range record.Candidates {
			if candidates[candidate.Handle] {
				continue
			}
			candidates[candidate.Handle] = true
			for _, kind := range []string{"birth", "death"} {
				eventHandles = append(eventHandles, selectedEvent(people[candidate.Handle], kind))
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	detail, err := readCandidateDetail(ctx, lookup, client, candidates, eventHandles, people)
	if err != nil {
		return err
	}
	for i := range mapping.Records {
		record := &mapping.Records[i]
		for j := range record.Candidates {
			if err := ctx.Err(); err != nil {
				return err
			}
			detail.enrich(&record.Candidates[j], hints[record.Source])
		}
		rankCandidates(record.Candidates)
	}
	return nil
}

// candidateDetail holds the native vital events, places and parent families
// of every name candidate.
type candidateDetail struct {
	people, events, places map[string]resource.Object
	familiesByPerson       map[string][]resource.FamilyMembership
}

func readCandidateDetail(ctx context.Context, lookup *resource.Lookup, client *gramps.Client, candidates map[string]bool, eventHandles []string, people map[string]resource.Object) (candidateDetail, error) {
	detail := candidateDetail{people: people, familiesByPerson: map[string][]resource.FamilyMembership{}}
	var err error
	if detail.events, err = recordsForCandidates(ctx, lookup, resource.Events, eventHandles); err != nil {
		return detail, err
	}
	placeHandles := []string{}
	for _, event := range detail.events {
		placeHandles = append(placeHandles, event.Str("place"))
	}
	if detail.places, err = recordsForCandidates(ctx, lookup, resource.Places, placeHandles); err != nil {
		return detail, err
	}
	families, err := resource.FamilyMembershipsForPeople(ctx, client, slices.Sorted(maps.Keys(candidates)), len(people))
	if err != nil {
		return detail, err
	}
	for _, family := range families {
		seen := map[string]bool{}
		for _, handle := range family.Members() {
			if candidates[handle] && !seen[handle] {
				detail.familiesByPerson[handle] = append(detail.familiesByPerson[handle], family)
				seen[handle] = true
			}
		}
	}
	return detail, nil
}

// enrich adds a candidate's vital dates, places, relatives and the agreements
// or conflicts they show with the source person.
func (d candidateDetail) enrich(candidate *Candidate, source personHints) {
	person := d.people[candidate.Handle]
	for _, kind := range []string{"birth", "death"} {
		if event := d.events[selectedEvent(person, kind)]; event != nil {
			d.addVitalEvidence(candidate, source, kind, event)
		}
	}
	for _, family := range d.familiesByPerson[candidate.Handle] {
		for _, handle := range []string{family.Father, family.Mother} {
			if handle != "" && handle != candidate.Handle {
				candidate.Relatives = append(candidate.Relatives, resource.NameText(d.people[handle].Obj("primary_name")))
			}
		}
	}
}

func (d candidateDetail) addVitalEvidence(candidate *Candidate, source personHints, kind string, event resource.Object) {
	date := dates.DateText(event.Obj("date"))
	if kind == "birth" {
		candidate.Birth = date
	} else {
		candidate.Death = date
	}
	placeNames := nativePlaceNames(d.places[event.Str("place")])
	if len(placeNames) != 0 {
		candidate.Places = append(candidate.Places, placeNames[0])
		if slices.ContainsFunc(placeNames, func(name string) bool { return slices.Contains(source.places, normalized(name)) }) && !slices.Contains(candidate.Reasons, "place agrees") {
			candidate.Reasons = append(candidate.Reasons, "place agrees")
		}
	}
	year := dates.Year(event.Obj("date"))
	if year == 0 || source.years[kind] == 0 {
		return
	}
	switch gap := max(year-source.years[kind], source.years[kind]-year); {
	case gap == 0:
		candidate.Reasons = append(candidate.Reasons, kind+" year agrees")
	case gap <= yearTolerance:
		candidate.Reasons = append(candidate.Reasons, fmt.Sprintf("%s year close (%d apart)", kind, gap))
	default:
		candidate.Conflicts = append(candidate.Conflicts, fmt.Sprintf("%s years differ (%d apart)", kind, gap))
	}
}

// rankCandidates orders candidates by net agreement, where each conflict
// cancels one agreement, then by name similarity and handle.
func rankCandidates(candidates []Candidate) {
	slices.SortFunc(candidates, func(a, b Candidate) int {
		if a, b := len(a.Reasons)-len(a.Conflicts), len(b.Reasons)-len(b.Conflicts); a != b {
			return b - a
		}
		if a.NameSimilarity != b.NameSimilarity {
			if a.NameSimilarity > b.NameSimilarity {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Handle, b.Handle)
	})
}
func recordsForCandidates(ctx context.Context, lookup *resource.Lookup, t resource.Type, handles []string) (map[string]resource.Object, error) {
	if err := lookup.Batch(ctx, t, handles); err != nil {
		return nil, err
	}
	records := map[string]resource.Object{}
	for _, handle := range handles {
		if handle == "" || records[handle] != nil {
			continue
		}
		record, err := lookup.ByHandle(ctx, t, handle)
		if err != nil {
			return nil, err
		}
		records[handle] = record
	}
	return records, nil
}
