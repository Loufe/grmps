package importplan

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type CoveragePerson struct {
	Ref          string   `json:"ref"`
	Name         string   `json:"name"`
	Keys         []string `json:"keys"`
	Live         []string `json:"live,omitempty"`
	Status       string   `json:"status"`
	Relationship string   `json:"relationship,omitempty"`
	Excluded     bool     `json:"previously_excluded,omitempty"`
	Queue        string   `json:"queue,omitempty"`
	Isolated     bool     `json:"isolated,omitempty"`
	Placeholder  bool     `json:"possible_placeholder,omitempty"`
}

type Coverage struct {
	QueueAbsent       []string                      `json:"queued_keys_absent_from_source,omitempty"`
	Candidates        map[string]int                `json:"candidate_relationships,omitempty"`
	NoteKeys          map[string]int                `json:"recognized_keys_per_note,omitempty"`
	Source            int                           `json:"source_people"`
	Live              int                           `json:"live_people"`
	Counts            map[string]int                `json:"counts"`
	Relationships     map[string]int                `json:"missing_relationships,omitempty"`
	Records           []CoveragePerson              `json:"records,omitempty"`
	DuplicateSource   map[string][]string           `json:"duplicate_source_keys,omitempty"`
	DuplicateLive     map[string][]string           `json:"duplicate_live_keys,omitempty"`
	LiveDiagnostics   []resource.IdentityDiagnostic `json:"live_diagnostics,omitempty"`
	SourceDiagnostics []collection.Diagnostic       `json:"source_diagnostics,omitempty"`
}

func (out Coverage) RenderText(p *output.Layout) { output.WriteData(p, out) }

func reachable(s *collection.Snapshot, seeds []string, direction string) map[string]bool {
	seen := map[string]bool{}
	todo := slices.Clone(seeds)
	for _, ref := range todo {
		seen[ref] = true
	}
	for i := 0; i < len(todo); i++ {
		for _, ref := range s.Relatives(todo[i], direction) {
			if !seen[ref] {
				seen[ref] = true
				todo = append(todo, ref)
			}
		}
	}
	return seen
}

func relationships(s *collection.Snapshot, root string) (map[string]string, error) {
	classes := map[string]string{}
	if root == "" {
		return classes, nil
	}
	r, err := s.Get(root)
	if err != nil || r.Person == nil {
		return nil, fmt.Errorf("unknown source person %q", root)
	}
	ancestors := reachable(s, []string{root}, "ancestors")
	lineage := reachable(s, slices.Collect(maps.Keys(ancestors)), "descendants")
	for ref := range reachable(s, []string{root}, "relationships") {
		classes[ref] = "in-law"
	}
	for ref := range lineage {
		for _, partner := range s.Relatives(ref, "spouses") {
			classes[partner] = "spouse"
		}
	}
	for ref := range lineage {
		classes[ref] = "collateral"
	}
	for ancestor := range ancestors {
		if ancestor == root {
			continue
		}
		for _, child := range s.Relatives(ancestor, "descendants") {
			classes[child] = "child-of-ancestor"
		}
		for _, partner := range s.Relatives(ancestor, "spouses") {
			if !lineage[partner] {
				classes[partner] = "spouse-of-ancestor"
			}
		}
	}
	for ref := range reachable(s, []string{root}, "descendants") {
		classes[ref] = "descendant"
	}
	for ref := range ancestors {
		classes[ref] = "ancestor"
	}
	classes[root] = "root"
	return classes, nil
}

func duplicates(index map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range index {
		if len(v) > 1 {
			out[k] = v
		}
	}
	return out
}

func (out *Coverage) liveIndex(live []resource.Object) (map[string][]string, map[string]bool) {
	targets := map[string][]string{}
	blocked := map[string]bool{}
	for _, p := range live {
		ids, issues := resource.InspectPersonIdentities(p)
		ref := p.Str("gramps_id")
		if ref == "" {
			ref = p.Str("handle")
		}
		for _, issue := range issues {
			if issue.Provider == "ancestry" {
				out.LiveDiagnostics = append(out.LiveDiagnostics, issue)
				blocked[ref] = true
			}
		}
		for _, id := range ids {
			if id.Provider == "ancestry" {
				targets[id.ID] = append(targets[id.ID], ref)
			}
		}
	}
	return targets, blocked
}

func knownComponent(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && !strings.EqualFold(value, "[Unknown]")
}

func sourceIndex(s *collection.Snapshot) (map[string][]string, []CoveragePerson) {
	sources := map[string][]string{}
	rows := []CoveragePerson{}
	for _, p := range s.Records {
		if p.Person == nil {
			continue
		}
		row := CoveragePerson{Ref: p.Ref, Name: p.Label, Isolated: len(s.Relatives(p.Ref, "relationships")) == 0}
		row.Placeholder = true
		for _, n := range s.Names(p.Ref) {
			if n.Name != nil && (knownComponent(n.Name.Given) || knownComponent(n.Name.Surname)) {
				row.Placeholder = false
			}
		}
		trees := map[string]string{}
		for _, id := range p.Identities {
			if id.Provider != "ancestry" || slices.Contains(row.Keys, id.ID) {
				continue
			}
			if old := trees[id.Tree]; old != "" && old != id.ID {
				row.Status = "conflict"
			}
			trees[id.Tree] = id.ID
			row.Keys = append(row.Keys, id.ID)
			sources[id.ID] = append(sources[id.ID], p.Ref)
		}
		rows = append(rows, row)
	}
	return sources, rows
}

func (row *CoveragePerson) match(sources, targets map[string][]string, blocked map[string]bool) {
	for _, key := range row.Keys {
		if len(sources[key]) > 1 || len(targets[key]) > 1 {
			row.Status = "conflict"
		}
		row.Live = append(row.Live, targets[key]...)
	}
	slices.Sort(row.Live)
	row.Live = slices.Compact(row.Live)
	switch {
	case row.Status == "conflict" || len(row.Live) > 1:
		row.Status = "conflict"
	case len(row.Live) == 1:
		row.Status = "matched"
		if blocked[row.Live[0]] {
			row.Status = "conflict"
		}
	case len(row.Keys) == 0:
		row.Status = "unkeyed"
	default:
		row.Status = "missing"
	}
}

type CoverageLists struct {
	Queued, Excluded map[string]bool
	NoteKeys         map[string]int
}

func (row CoveragePerson) in(list map[string]bool) bool {
	return list[row.Ref] || slices.ContainsFunc(row.Keys, func(k string) bool { return list[k] })
}

func (out *Coverage) count(row *CoveragePerson, rel map[string]string, lists CoverageLists) {
	out.Counts[row.Status]++
	row.Excluded = row.in(lists.Excluded)
	if row.Excluded {
		out.Counts["previously_excluded"]++
	}
	if row.Isolated {
		out.Counts["isolated"]++
	}
	if row.Placeholder {
		out.Counts["possible_placeholder"]++
	}
	if len(rel) > 0 {
		row.Relationship = rel[row.Ref]
		if row.Relationship == "" {
			row.Relationship = "disconnected"
		}
		if row.Status == "missing" {
			out.Relationships[row.Relationship]++
		}
	}
	if lists.Queued != nil && row.Status == "missing" {
		row.Queue = "unqueued"
		if row.in(lists.Queued) {
			row.Queue = "queued"
		}
		out.Counts[row.Queue]++
	}
	if row.Status == "missing" && row.Queue != "queued" && !row.Excluded && !row.Placeholder {
		out.Counts["candidates"]++
		if row.Relationship != "" {
			out.Candidates[row.Relationship]++
		}
	}
}

func CoverageReview(s *collection.Snapshot, live []resource.Object, root string, lists CoverageLists, detail bool) (Coverage, error) {
	rel, err := relationships(s, root)
	if err != nil {
		return Coverage{}, err
	}
	out := Coverage{NoteKeys: lists.NoteKeys, Live: len(live), Counts: map[string]int{}, Relationships: map[string]int{}, Candidates: map[string]int{}}
	targets, blocked := out.liveIndex(live)
	sources, rows := sourceIndex(s)
	for _, d := range s.Diagnostics {
		if d.Table == "AncestryTable" {
			out.SourceDiagnostics = append(out.SourceDiagnostics, d)
		}
	}
	out.Source = len(rows)
	out.Counts["candidates"] = 0
	for k := range lists.Queued {
		if len(sources[k]) == 0 && !strings.HasPrefix(k, "person:") {
			out.QueueAbsent = append(out.QueueAbsent, k)
		}
	}
	slices.Sort(out.QueueAbsent)
	out.DuplicateLive = duplicates(targets)
	out.DuplicateSource = duplicates(sources)
	for _, row := range rows {
		row.match(sources, targets, blocked)
		out.count(&row, rel, lists)
		if detail {
			out.Records = append(out.Records, row)
		}
	}
	return out, nil
}
