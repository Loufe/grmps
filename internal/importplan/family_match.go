package importplan

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

type FamilyCandidate struct {
	Handle   string            `json:"handle"`
	GrampsID string            `json:"gramps_id"`
	Reasons  []string          `json:"reasons"`
	Parents  []resource.Object `json:"parents"`
	Record   resource.Object   `json:"record"`
}

type familyEndpoints struct {
	source, father, mother string
	children               map[string]bool
	parents                []resource.Object
}

// findFamilyCandidates offers every native family sharing a resolved parent or
// child with a family being created. Missing, unresolved and created source
// parents agree with any native parent, but resolved parents must not conflict.
func findFamilyCandidates(ctx context.Context, client *gramps.Client, snapshot *collection.Snapshot, records []Match) (map[string][]FamilyCandidate, error) {
	result := map[string][]FamilyCandidate{}
	bySource := map[string]*Match{}
	for i := range records {
		bySource[records[i].Source] = &records[i]
	}
	requests := []familyEndpoints{}
	people := []string{}
	for _, match := range records {
		if match.Kind != "family" || match.Action != ActionCreate {
			continue
		}
		endpoints, resolved, err := createdFamilyEndpoints(snapshot, match.Source, bySource)
		if err != nil {
			return nil, err
		}
		people = append(people, resolved...)
		if endpoints.father != "" || endpoints.mother != "" || len(endpoints.children) > 0 {
			requests = append(requests, endpoints)
		}
	}
	if len(requests) == 0 {
		return result, nil
	}
	families, err := resource.FamiliesForPeople(ctx, client, people)
	if err != nil {
		return nil, err
	}
	members, err := familiesByMember(families)
	if err != nil {
		return nil, err
	}
	for _, endpoints := range requests {
		// Only a family sharing a resolved endpoint can agree; visit those in
		// the catalog's order.
		indices := slices.Concat(members[endpoints.father], members[endpoints.mother])
		for child := range endpoints.children {
			indices = append(indices, members[child]...)
		}
		slices.Sort(indices)
		for _, index := range slices.Compact(indices) {
			family := families[index]
			reasons, err := familyAgreement(family, endpoints)
			if err != nil {
				return nil, err
			}
			if len(reasons) == 0 {
				continue
			}
			copy, err := resource.Clone(family)
			if err != nil {
				return nil, err
			}
			result[endpoints.source] = append(result[endpoints.source], FamilyCandidate{Handle: family.Str("handle"), GrampsID: family.Str("gramps_id"), Reasons: reasons, Parents: endpoints.parents, Record: copy})
		}
	}
	return result, nil
}

// familiesByMember indexes families by the handle of each parent and child.
func familiesByMember(families []resource.Object) (map[string][]int, error) {
	members := map[string][]int{}
	for index, family := range families {
		children, _, err := family.ObjectsField("child_ref_list")
		if err != nil {
			return nil, err
		}
		handles := []string{family.Str("father_handle"), family.Str("mother_handle")}
		for _, child := range children {
			handles = append(handles, child.Str("ref"))
		}
		for _, handle := range handles {
			if handle != "" {
				members[handle] = append(members[handle], index)
			}
		}
	}
	return members, nil
}

// createdFamilyEndpoints collects the resolved parents and children of a
// source family being created, returning their handles in link order.
func createdFamilyEndpoints(snapshot *collection.Snapshot, source string, bySource map[string]*Match) (familyEndpoints, []string, error) {
	people := []string{}
	endpoints := familyEndpoints{source: source, children: map[string]bool{}, parents: []resource.Object{}}
	for _, link := range snapshot.Outgoing(source) {
		if !slices.Contains([]string{"father", "mother", "child"}, link.Kind) {
			continue
		}
		person := bySource[link.To]
		if person == nil || person.Action != ActionExisting || person.Ref == "" {
			continue
		}
		people = append(people, person.Ref)
		if link.Kind == "child" {
			endpoints.children[person.Ref] = true
			continue
		}
		if link.Kind == "father" {
			if endpoints.father != "" {
				return endpoints, nil, fmt.Errorf("family %s repeats its father endpoint", source)
			}
			endpoints.father = person.Ref
		} else {
			if endpoints.mother != "" {
				return endpoints, nil, fmt.Errorf("family %s repeats its mother endpoint", source)
			}
			endpoints.mother = person.Ref
		}
		parent := resource.Object{"role": link.Kind, "handle": person.Ref, "source": person.Source, "source_label": person.Label}
		if person.Snapshot != nil {
			parent["gramps_id"] = person.Snapshot.Str("gramps_id")
			parent["name"] = resource.NameText(person.Snapshot.Obj("primary_name"))
		}
		endpoints.parents = append(endpoints.parents, parent)
	}
	return endpoints, people, nil
}

// familyAgreement returns the resolved endpoints a native family shares with
// the source family, or none when a resolved source parent differs from a
// known native parent in the same role.
func familyAgreement(family resource.Object, endpoints familyEndpoints) ([]string, error) {
	var reasons []string
	for _, parent := range []struct{ role, source, native string }{
		{"father", endpoints.father, family.Str("father_handle")},
		{"mother", endpoints.mother, family.Str("mother_handle")},
	} {
		if parent.source == "" || parent.native == "" {
			continue
		}
		if parent.source != parent.native {
			return nil, nil
		}
		reasons = append(reasons, "resolved "+parent.role+" agrees")
	}
	children, _, err := family.ObjectsField("child_ref_list")
	if err != nil {
		return nil, err
	}
	shared := 0
	for _, child := range children {
		if endpoints.children[child.Str("ref")] {
			shared++
		}
	}
	if shared > 0 {
		reasons = append(reasons, fmt.Sprintf("%d resolved child endpoints agree", shared))
	}
	return reasons, nil
}

func reviewFamilyCreation(records []Match, candidates map[string][]FamilyCandidate) error {
	unreviewed := []string{}
	for _, record := range records {
		if record.FamilyChoice != "" && (record.Kind != "family" || record.Action != ActionCreate || record.FamilyChoice != "create") {
			return fmt.Errorf("family_choice on %s is only valid as create on a family creation", record.Source)
		}
		if record.Kind == "family" && record.Action == ActionCreate && len(candidates[record.Source]) > 0 && record.FamilyChoice != "create" {
			unreviewed = append(unreviewed, record.Source)
		}
	}
	if len(unreviewed) > 0 {
		return fmt.Errorf("existing families agree with resolved endpoints for %s; inspect family_candidates, choose action existing with ref, or explicitly set action create and family_choice create", strings.Join(unreviewed, ", "))
	}
	return nil
}
