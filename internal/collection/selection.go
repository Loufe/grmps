package collection

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/Loufe/grmps/internal/graph"
)

type Selection struct {
	People      []string `json:"people"`
	Exclude     []string `json:"exclude"`
	Ancestors   int      `json:"ancestors"`
	Descendants int      `json:"descendants"`
	Siblings    bool     `json:"siblings"`
	Spouses     bool     `json:"include_spouses"`
	MaxPeople   int      `json:"max_people"`
}

func (o Selection) Validate() error {
	if len(o.People) == 0 {
		return fmt.Errorf("supply at least one --person")
	}
	if o.Ancestors < 0 || o.Ancestors > 20 || o.Descendants < 0 || o.Descendants > 20 {
		return fmt.Errorf("ancestor/descendant generations must be between 0 and 20")
	}
	if o.MaxPeople < 1 || o.MaxPeople > 10000 {
		return fmt.Errorf("max-people must be between 1 and 10000")
	}
	for _, ref := range o.People {
		if slices.Contains(o.Exclude, ref) {
			return fmt.Errorf("seed %s is also excluded", ref)
		}
	}
	return nil
}

type Boundary struct {
	Ref     string         `json:"ref"`
	Reason  string         `json:"reason"`
	Person  Record         `json:"person"`
	Summary map[string]any `json:"summary"`
	Names   []BoundaryName `json:"names"`
}
type BoundaryName struct {
	Given    string `json:"given"`
	Surname  string `json:"surname"`
	Nickname string `json:"nickname,omitempty"`
}
type Bundle struct {
	Version     int          `json:"version"`
	Origin      Origin       `json:"origin"`
	Tables      []Table      `json:"tables,omitempty"`
	Selection   Selection    `json:"selection"`
	Selected    []string     `json:"selected"`
	Records     []Record     `json:"records"`
	Links       []Link       `json:"links"`
	Boundaries  []Boundary   `json:"boundaries"`
	MediaRoot   string       `json:"media_root,omitempty"`
	Media       []MediaFile  `json:"media"`
	Diagnostics []Diagnostic `json:"diagnostics"`
	Complete    bool         `json:"complete"`
}

// Extract selects people first, then closes over supporting records without
// expanding through an unselected relative or witness.
func (s *Snapshot) Extract(ctx context.Context, o Selection) (Bundle, error) {
	if err := o.Validate(); err != nil {
		return Bundle{}, err
	}
	for _, ref := range append(slices.Clone(o.People), o.Exclude...) {
		r, err := s.Get(ref)
		if err != nil {
			return Bundle{}, err
		}
		if r.Kind != "person" {
			return Bundle{}, fmt.Errorf("%s is not a person", ref)
		}
	}
	people, err := s.selectPeople(ctx, o)
	if err != nil {
		return Bundle{}, err
	}
	b := Bundle{Version: BundleVersion, Origin: s.Origin, Selection: o, Selected: slices.Sorted(maps.Keys(people.selected)), Records: []Record{}, Links: []Link{}, Boundaries: []Boundary{}, MediaRoot: s.MediaRoot, Media: []MediaFile{}, Diagnostics: []Diagnostic{}, Complete: !people.limited}
	keep, err := s.closeDependencies(ctx, people, &b)
	if err != nil {
		return Bundle{}, err
	}
	for _, r := range s.Records {
		if keep[r.Ref] {
			b.Records = append(b.Records, r)
		}
	}
	if err := s.addBoundaries(people, &b); err != nil {
		return b, err
	}
	for _, m := range s.Media {
		if keep[m.Ref] {
			b.Media = append(b.Media, m)
		}
	}
	for _, d := range s.Diagnostics {
		if d.Ref == "" || keep[d.Ref] {
			b.Diagnostics = append(b.Diagnostics, d)
			if d.Severity == "error" || d.Ref != "" {
				b.Complete = false
			}
		}
	}
	b.Tables = s.selectedGEDCOMTables(b.Records, b.Boundaries)
	return b, nil
}

// personSelection tracks the selected people and why each unselected person
// encountered along the way became a boundary.
type personSelection struct {
	Selection
	selected map[string]bool
	reasons  map[string]string
	limited  bool
}

func (p *personSelection) add(ref string) bool {
	if p.selected[ref] {
		return false
	}
	if slices.Contains(p.Exclude, ref) {
		p.reasons[ref] = "excluded"
		return false
	}
	if len(p.selected) >= p.MaxPeople {
		p.reasons[ref] = "max_people"
		p.limited = true
		return false
	}
	p.selected[ref] = true
	return true
}

func (s *Snapshot) selectPeople(ctx context.Context, o Selection) (*personSelection, error) {
	p := &personSelection{Selection: o, selected: map[string]bool{}, reasons: map[string]string{}}
	for _, ref := range o.People {
		p.add(ref)
	}
	if len(p.selected) < len(slices.Compact(slices.Sorted(slices.Values(o.People)))) {
		return nil, fmt.Errorf("max-people cannot hold all seeds")
	}
	if err := s.selectGenerations(ctx, p, "ancestors", o.Ancestors); err != nil {
		return nil, err
	}
	if err := s.selectGenerations(ctx, p, "descendants", o.Descendants); err != nil {
		return nil, err
	}
	if o.Siblings {
		for _, seed := range o.People {
			// Half siblings may be recorded in a different family: follow each
			// recorded parent to every child, rather than just one family.
			for _, parent := range s.relatives(seed, "ancestors") {
				for _, child := range s.relatives(parent, "descendants") {
					p.add(child)
				}
			}
		}
	}
	if o.Spouses {
		for _, ref := range slices.Sorted(maps.Keys(p.selected)) {
			for _, partner := range s.relatives(ref, "spouses") {
				p.add(partner)
			}
		}
	}
	return p, nil
}

// selectGenerations walks from the seeds in one direction, continuing through
// already selected relatives but not through excluded or over-limit ones.
func (s *Snapshot) selectGenerations(ctx context.Context, p *personSelection, direction string, generations int) error {
	frontier := slices.Clone(p.People)
	visited := map[string]bool{}
	for _, ref := range frontier {
		visited[ref] = true
	}
	for depth := 0; depth < generations && len(frontier) > 0; depth++ {
		next := []string{}
		for _, ref := range frontier {
			if err := ctx.Err(); err != nil {
				return err
			}
			for _, relative := range s.relatives(ref, direction) {
				if visited[relative] {
					continue
				}
				visited[relative] = true
				wasSelected := p.selected[relative]
				if p.add(relative) || wasSelected {
					next = append(next, relative)
				}
			}
		}
		frontier = next
	}
	return nil
}

// closeDependencies returns the selected people, their families and every
// record reachable from them without passing through an unselected person. It
// records traversed links and missing references in b.
func (s *Snapshot) closeDependencies(ctx context.Context, p *personSelection, b *Bundle) (map[string]bool, error) {
	keep := map[string]bool{}
	queue := slices.Clone(b.Selected)
	for _, ref := range b.Selected {
		keep[ref] = true
		for _, l := range s.Incoming(ref) {
			if familyRole(l.Kind) {
				if !keep[l.From] {
					keep[l.From] = true
					queue = append(queue, l.From)
				}
			}
		}
	}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, l := range s.Outgoing(queue[i]) {
			target, err := s.Get(l.To)
			if err != nil {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{Severity: "error", Code: "missing_reference", Ref: l.To, Message: "selected dependency is missing"})
				b.Complete = false
				continue
			}
			b.Links = append(b.Links, l)
			if target.Kind == "person" && !p.selected[target.Ref] {
				if p.reasons[target.Ref] == "" {
					p.reasons[target.Ref] = "outside_selection"
				}
				continue
			}
			if !keep[target.Ref] {
				keep[target.Ref] = true
				queue = append(queue, target.Ref)
			}
		}
	}
	return keep, nil
}

func (s *Snapshot) addBoundaries(p *personSelection, b *Bundle) error {
	for _, ref := range slices.Sorted(maps.Keys(p.reasons)) {
		if p.selected[ref] {
			continue
		}
		r, err := s.Get(ref)
		if err != nil {
			b.Complete = false
			continue
		}
		boundary := Boundary{Ref: ref, Reason: p.reasons[ref], Person: *r, Summary: s.PersonSummary(r).saved(), Names: []BoundaryName{}}
		for _, link := range s.Outgoing(ref) {
			if link.Kind == "name" {
				name, err := s.Get(link.To)
				if err != nil {
					return err
				}
				boundary.Names = append(boundary.Names, BoundaryName{Given: name.Name.Given, Surname: name.Name.Surname, Nickname: name.Name.Nickname})
			}
		}
		b.Boundaries = append(b.Boundaries, boundary)
	}
	return nil
}
func (s *Snapshot) relatives(ref, direction string) []string {
	result := []string{}
	add := func(from, to string, partner bool) {
		target, _, ok := graph.Orient(ref, from, to, direction, partner)
		if !ok || target == ref {
			return
		}
		if r, err := s.Get(target); err == nil && r.Kind == "person" && !slices.Contains(result, target) {
			result = append(result, target)
		}
	}
	for _, member := range s.Incoming(ref) {
		if !familyRole(member.Kind) {
			continue
		}
		parents := []string{}
		children := []string{}
		for _, link := range s.Outgoing(member.From) {
			if link.Kind == "father" || link.Kind == "mother" {
				parents = append(parents, link.To)
			}
			if link.Kind == "child" {
				children = append(children, link.To)
			}
		}
		for _, parent := range parents {
			for _, child := range children {
				add(parent, child, false)
			}
		}
		for i, parent := range parents {
			for _, other := range parents[i+1:] {
				add(parent, other, true)
			}
		}
	}
	return result
}
