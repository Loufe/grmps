package importplan

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type FamilyReview struct {
	LiveFamily    resource.RecordRef   `json:"live_family"`
	SourceFamily  string               `json:"source_family,omitempty"`
	Anchors       []FamilyAnchor       `json:"anchors"`
	Members       []FamilyReviewMember `json:"members"`
	Evidence      []FamilyEvidence     `json:"evidence"`
	Images        []CaptureImage       `json:"images"`
	Diagnostics   []string             `json:"diagnostics"`
	ReviewWork    FamilyReviewWork     `json:"review_work"`
	SelectionWork *FamilyReviewWork    `json:"selection_work,omitempty"`
	Bundle        string               `json:"bundle,omitempty"`
}

type FamilyAnchor struct {
	resource.RecordRef
	Role     string   `json:"role"`
	Keys     []string `json:"keys,omitempty"`
	Source   string   `json:"source,omitempty"`
	Families []string `json:"families,omitempty"`
	Status   string   `json:"status"`
}

type FamilyReviewMember struct {
	Source     string      `json:"source"`
	Name       string      `json:"name"`
	Role       string      `json:"role"`
	Live       string      `json:"live,omitempty"`
	Status     string      `json:"status"`
	Candidates []Candidate `json:"candidates,omitempty"`
}

type FamilyEvidence struct {
	Ref    string   `json:"ref"`
	Kind   string   `json:"kind"`
	Label  string   `json:"label,omitempty"`
	Owners []string `json:"owners,omitempty"`
}

type FamilyReviewWork struct {
	People     []string       `json:"people"`
	Records    map[string]int `json:"source_records_by_kind"`
	Boundaries int            `json:"boundaries"`
	Complete   bool           `json:"complete"`
}

func (r FamilyReview) RenderText(p *output.Layout) { output.WriteData(p, r) }

type liveFamilyMember struct {
	handle string
	role   string
}

func readFamilyAnchors(ctx context.Context, lookup *resource.Lookup, family resource.Object, snapshot *collection.Snapshot) ([]FamilyAnchor, error) {
	members := []liveFamilyMember{{family.Str("father_handle"), "father"}, {family.Str("mother_handle"), "mother"}}
	for _, child := range resource.ChildHandles(family) {
		members = append(members, liveFamilyMember{child, "child"})
	}
	handles := []string{}
	for _, member := range members {
		if member.handle != "" {
			handles = append(handles, member.handle)
		}
	}
	if err := lookup.Batch(ctx, resource.People, handles); err != nil {
		return nil, err
	}
	index, rows := sourceIndex(snapshot)
	byRef := map[string]CoveragePerson{}
	for _, row := range rows {
		byRef[row.Ref] = row
	}
	anchors := []FamilyAnchor{}
	for _, member := range members {
		if member.handle == "" {
			continue
		}
		person, err := lookup.ByHandle(ctx, resource.People, member.handle)
		if err != nil {
			return nil, err
		}
		anchors = append(anchors, familyAnchor(person, member.role, snapshot, index, byRef))
	}
	return anchors, nil
}

func familyAnchor(person resource.Object, role string, snapshot *collection.Snapshot, index map[string][]string, byRef map[string]CoveragePerson) FamilyAnchor {
	anchor := FamilyAnchor{RecordRef: resource.RefOf(resource.People, person), Role: role, Status: "missing_key"}
	ids, issues := resource.InspectPersonIdentities(person)
	targets := map[string]bool{}
	for _, id := range ids {
		if id.Provider != "ancestry" {
			continue
		}
		anchor.Keys = append(anchor.Keys, id.ID)
		for _, ref := range index[id.ID] {
			targets[ref] = true
		}
	}
	if slices.ContainsFunc(issues, func(issue resource.IdentityDiagnostic) bool { return issue.Provider == "ancestry" }) || len(targets) > 1 {
		anchor.Status = "conflicting_identity"
		return anchor
	}
	if len(anchor.Keys) > 0 {
		anchor.Status = "missing_source_person"
	}
	for ref := range targets {
		anchor.Source = ref
		if byRef[ref].Status == "conflict" {
			anchor.Status = "conflicting_identity"
			return anchor
		}
		anchor.Status = "missing_source_membership"
		for _, link := range snapshot.Incoming(ref) {
			if link.Kind == role || isParentRole(role) && isParentRole(link.Kind) {
				anchor.Families = append(anchor.Families, link.From)
			}
		}
		if len(anchor.Families) > 0 {
			anchor.Status = "anchored"
		}
	}
	slices.Sort(anchor.Families)
	anchor.Families = slices.Compact(anchor.Families)
	return anchor
}

func isParentRole(role string) bool { return role == "father" || role == "mother" }

func anchoredFamily(anchors []FamilyAnchor) (string, error) {
	var candidates []string
	used := map[string]bool{}
	for _, anchor := range anchors {
		if anchor.Status == "conflicting_identity" || anchor.Status == "missing_source_membership" || anchor.Source != "" && used[anchor.Source] {
			return "", fmt.Errorf("conflicting family anchor for %s; review the identities and family memberships", anchor.TextLabel())
		}
		if anchor.Status != "anchored" {
			continue
		}
		used[anchor.Source] = true
		if candidates == nil {
			candidates = slices.Clone(anchor.Families)
			continue
		}
		candidates = slices.DeleteFunc(candidates, func(ref string) bool { return !slices.Contains(anchor.Families, ref) })
	}
	if len(candidates) != 1 {
		return "", fmt.Errorf("found %d source families consistent with the live anchors; inspect the anchor report", len(candidates))
	}
	return candidates[0], nil
}

func ReviewFamily(ctx context.Context, client *gramps.Client, snapshot *collection.Snapshot, ref string, children bool, selected []string, mediaRoot string) (FamilyReview, collection.Bundle, error) {
	report := FamilyReview{Members: []FamilyReviewMember{}, Diagnostics: []string{}}
	lookup := resource.NewLookup(client)
	family, err := lookup.Find(ctx, resource.Families, ref)
	if err != nil {
		return report, collection.Bundle{}, err
	}
	report.LiveFamily = resource.RefOf(resource.Families, family)
	report.Anchors, err = readFamilyAnchors(ctx, lookup, family, snapshot)
	if err != nil {
		return report, collection.Bundle{}, err
	}
	report.SourceFamily, err = anchoredFamily(report.Anchors)
	if err != nil {
		return report, collection.Bundle{}, err
	}
	bundle, export, err := report.familySelections(ctx, snapshot, children, selected, mediaRoot)
	if err != nil {
		return report, collection.Bundle{}, err
	}
	mapping, err := MatchCollection(ctx, client, bundle, nil, MatchOptions{IncludeOppositeSex: true})
	if err != nil {
		return report, collection.Bundle{}, err
	}
	report.applyFamilyMatches(mapping)
	if err := report.checkAnchorDiagnostics(mapping.IdentityDiagnostics); err != nil {
		return report, collection.Bundle{}, err
	}
	if err := report.familyEvidence(bundle); err != nil {
		return report, collection.Bundle{}, err
	}
	return report, export, nil
}

func (r *FamilyReview) checkAnchorDiagnostics(issues []resource.IdentityDiagnostic) error {
	for _, issue := range issues {
		if issue.Provider != "ancestry" {
			continue
		}
		for _, anchor := range r.Anchors {
			if issue.Handle == anchor.Handle {
				return fmt.Errorf("%s: %s", anchor.TextLabel(), issue.Message)
			}
		}
	}
	return nil
}

func (r *FamilyReview) familySelections(ctx context.Context, snapshot *collection.Snapshot, children bool, selected []string, mediaRoot string) (collection.Bundle, collection.Bundle, error) {
	people := map[string]bool{}
	for _, link := range snapshot.Outgoing(r.SourceFamily) {
		if !isParentRole(link.Kind) && (!children || link.Kind != "child") {
			continue
		}
		person, err := snapshot.Get(link.To)
		if err != nil || person.Kind != "person" {
			return collection.Bundle{}, collection.Bundle{}, fmt.Errorf("family member %s is unavailable in the snapshot", link.To)
		}
		r.Members = append(r.Members, FamilyReviewMember{Source: person.Ref, Name: person.Label, Role: link.Kind})
		people[person.Ref] = true
	}
	for _, ref := range selected {
		if !people[ref] {
			return collection.Bundle{}, collection.Bundle{}, fmt.Errorf("%s is outside the reviewed family selection; include children to select a child", ref)
		}
	}
	seeds := slices.Sorted(maps.Keys(people))
	bundle, err := snapshot.Extract(ctx, collection.Selection{People: seeds, MaxPeople: len(seeds)})
	if err != nil {
		return bundle, collection.Bundle{}, err
	}
	if mediaRoot != "" {
		// A family review should never hash every unrelated scan in the collection.
		// Resolve this family's dependencies once and let Extract filter them again
		// for the smaller, explicitly selected bundle.
		files := collection.NewSnapshot(snapshot.Origin)
		files.Records = bundle.Records
		if err := files.Finish(ctx, collection.ReadOptions{MediaRoot: mediaRoot}, "source changed during family review"); err != nil {
			return bundle, collection.Bundle{}, err
		}
		scoped := *snapshot
		scoped.MediaRoot, scoped.Media = files.MediaRoot, files.Media
		scoped.Diagnostics = slices.Concat(snapshot.Diagnostics, files.Diagnostics)
		snapshot = &scoped
		bundle, err = snapshot.Extract(ctx, bundle.Selection)
		if err != nil {
			return bundle, collection.Bundle{}, err
		}
	}
	r.ReviewWork = familyWork(bundle)
	if len(selected) == 0 {
		return bundle, collection.Bundle{}, nil
	}
	export, err := snapshot.Extract(ctx, collection.Selection{People: selected, MaxPeople: len(selected)})
	if err == nil {
		work := familyWork(export)
		r.SelectionWork = &work
	}
	return bundle, export, err
}

func familyWork(bundle collection.Bundle) FamilyReviewWork {
	summary := bundle.Summary()
	return FamilyReviewWork{People: summary.Selected, Records: summary.Counts, Boundaries: len(summary.Boundary), Complete: summary.Complete}
}

func (r *FamilyReview) applyFamilyMatches(mapping Mapping) {
	matches := map[string]Match{}
	for _, match := range mapping.Records {
		matches[match.Source] = match
	}
	for i, member := range r.Members {
		match := matches[member.Source]
		member.Candidates = match.Candidates
		member.Status = "missing_from_live_family"
		for _, anchor := range r.Anchors {
			if anchor.Source == member.Source {
				member.Live = anchor.GrampsID
				member.Status = "matched_live_member"
				if anchor.Role != member.Role {
					member.Status = "matched_with_role_difference"
				}
			}
		}
		if member.Live == "" && match.Action == ActionExisting {
			member.Live = match.Snapshot.Str("gramps_id")
			member.Status = "existing_outside_live_family"
		}
		if member.Live == "" && len(member.Candidates) > 0 {
			member.Status = "possible_duplicate"
		}
		r.Members[i] = member
	}
}

func (r *FamilyReview) familyEvidence(bundle collection.Bundle) error {
	capture, err := BindEvidenceCapture(bundle, nil)
	if err != nil {
		return err
	}
	r.Images = capture.Images
	bundleSnapshot, err := bundle.Snapshot()
	if err != nil {
		return err
	}
	for _, record := range bundle.Records {
		switch record.Kind {
		case "source", "citation", "media":
			if record.Kind == "citation" && !slices.ContainsFunc(bundleSnapshot.Outgoing(record.Ref), func(link collection.Link) bool { return link.Kind == "source" }) {
				r.Diagnostics = append(r.Diagnostics, fmt.Sprintf("%s has no linked source in the selection", record.Ref))
			}
			entry := FamilyEvidence{Ref: record.Ref, Kind: record.Kind, Label: record.Label}
			for _, link := range bundleSnapshot.Incoming(record.Ref) {
				entry.Owners = append(entry.Owners, link.From)
			}
			slices.Sort(entry.Owners)
			entry.Owners = slices.Compact(entry.Owners)
			r.Evidence = append(r.Evidence, entry)
		}
	}
	for _, diagnostic := range bundle.Diagnostics {
		r.Diagnostics = append(r.Diagnostics, strings.TrimSpace(diagnostic.Ref+" "+diagnostic.Message))
	}
	if len(r.Evidence) == 0 {
		r.Diagnostics = append(r.Diagnostics, "No sources, citations or media in the reviewed selection")
	}
	for _, image := range r.Images {
		if image.SHA256 == "" {
			r.Diagnostics = append(r.Diagnostics, fmt.Sprintf("%s original unverified (%s)", image.Ref, image.Status))
		}
	}
	return nil
}
