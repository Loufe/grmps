package merge

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/resource/schema"
)

var Lists = map[resource.Type][]string{
	resource.People:       {"alternate_names", "event_ref_list", "lds_ord_list", "media_list", "address_list", "attribute_list", "urls", "person_ref_list", "note_list", "citation_list", "tag_list", "family_list", "parent_family_list"},
	resource.Families:     {"event_ref_list", "lds_ord_list", "media_list", "child_ref_list", "attribute_list", "note_list", "citation_list", "tag_list"},
	resource.Events:       {"attribute_list", "note_list", "citation_list", "media_list", "tag_list"},
	resource.Places:       {"alt_loc", "alt_names", "media_list", "urls", "note_list", "citation_list", "tag_list", "placeref_list"},
	resource.Sources:      {"note_list", "media_list", "tag_list", "attribute_list", "reporef_list"},
	resource.Citations:    {"note_list", "media_list", "tag_list", "attribute_list"},
	resource.Repositories: {"address_list", "urls", "note_list", "tag_list"},
	resource.Media:        {"attribute_list", "note_list", "citation_list", "tag_list"},
	resource.Notes:        {"tag_list"},
}

func Prepare(ctx context.Context, client *gramps.Client, kind resource.Type, survivorRef, otherRef string) (planmodel.MergePlan, error) {
	server, tree, err := endpoint.Binding(ctx, client)
	if err != nil {
		return planmodel.MergePlan{}, err
	}
	return PrepareWith(ctx, client, resource.NewLookup(client), server, tree, kind, survivorRef, otherRef)
}

// PrepareSaved reads the bound candidate handles and checks the current
// blockers, discards and change count against the saved reconciliation plan.
func PrepareSaved(ctx context.Context, client *gramps.Client, saved planmodel.SavedMerge) (planmodel.MergePlan, error) {
	review, err := Prepare(ctx, client, saved.Type, "handle:"+saved.Survivor, "handle:"+saved.Other)
	if err != nil {
		return review, err
	}
	return review, saved.Reviewed(review)
}

// PrepareWith reads the candidates and their incoming records through lookup
// for a plan bound to server and tree, so a planning lookup reviews planned
// states and guards what it read, and a batch binds once.
func PrepareWith(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, server, tree string, kind resource.Type, survivorRef, otherRef string) (planmodel.MergePlan, error) {
	plan := planmodel.MergePlan{Type: kind, Server: server, Tree: tree, Incoming: []planmodel.MergeIncoming{}, Discarded: []string{}, Blockers: []string{}, Arguments: resource.Object{}}
	if Lists[kind] == nil {
		return plan, fmt.Errorf("%s does not support merging", kind.Name)
	}
	var err error
	plan.Survivor, err = lookup.Find(ctx, kind, survivorRef)
	if err != nil {
		return plan, err
	}
	plan.Other, err = lookup.Find(ctx, kind, otherRef)
	if err != nil {
		return plan, err
	}
	survivor, other := plan.Survivor.Str("handle"), plan.Other.Str("handle")
	if survivor == other {
		return plan, fmt.Errorf("merge candidates must be different records")
	}
	plan.Incoming, err = mergeIncoming(ctx, client, lookup, kind, survivor, other)
	if err != nil {
		return plan, err
	}
	plan.Discarded = discardedMergeFields(kind, plan.Survivor, plan.Other)
	switch kind {
	case resource.People:
		err = checkPersonMerge(&plan)
	case resource.Families:
		checkFamilyMerge(&plan)
	case resource.Events:
		err = checkEventMerge(ctx, lookup, &plan)
	case resource.Places:
		if len(resource.ReferenceLocations(plan.Survivor, kind, other))+len(resource.ReferenceLocations(plan.Other, kind, survivor)) > 0 {
			plan.Blockers = append(plan.Blockers, "place candidates reference each other; resolve enclosure before merging")
		}
	case resource.Media:
		err = checkMediaMerge(ctx, client, &plan)
	}
	if err != nil {
		return plan, err
	}
	slices.Sort(plan.Discarded)
	return plan, nil
}

// mergeIncoming reads every record referencing either candidate, in handle
// order, with the paths that reference each.
func mergeIncoming(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, kind resource.Type, survivor, other string) ([]planmodel.MergeIncoming, error) {
	incoming := map[string]resource.Reference{}
	for _, handle := range []string{survivor, other} {
		refs, err := resource.Incoming(ctx, client, kind, handle)
		if err != nil {
			return nil, err
		}
		for _, ref := range refs {
			incoming[ref.Type.Name+"/"+ref.Handle] = ref
		}
	}
	byType := map[resource.Type][]string{}
	for _, ref := range incoming {
		byType[ref.Type] = append(byType[ref.Type], ref.Handle)
	}
	for _, t := range slices.SortedFunc(maps.Keys(byType), resource.Type.Compare) {
		slices.Sort(byType[t])
		if err := lookup.Batch(ctx, t, byType[t]); err != nil {
			return nil, err
		}
	}
	entries := []planmodel.MergeIncoming{}
	for _, key := range slices.Sorted(maps.Keys(incoming)) {
		ref := incoming[key]
		record, err := lookup.ByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return nil, err
		}
		first, second := resource.ReferenceLocations(record, kind, survivor), resource.ReferenceLocations(record, kind, other)
		if len(first)+len(second) == 0 {
			return nil, fmt.Errorf("cannot locate authoritative backlink in %s %s; no merge sent", ref.Type.Singular, ref.Handle)
		}
		entries = append(entries, planmodel.MergeIncoming{Type: ref.Type, Record: record, SurvivorPaths: first, OtherPaths: second})
	}
	return entries, nil
}

// discardedMergeFields lists the other candidate's meaningful fields that the
// native merge replaces with the survivor's value.
func discardedMergeFields(kind resource.Type, survivor, other resource.Object) []string {
	discarded := []string{}
	for _, field := range slices.Sorted(maps.Keys(other)) {
		if slices.Contains(schema.ServerManaged, field) || field == "_class" || field == "private" || slices.Contains(Lists[kind], field) {
			continue
		}
		if kind == resource.People && slices.Contains([]string{"primary_name", "birth_ref_index", "death_ref_index"}, field) {
			continue
		}
		if kind == resource.Families && slices.Contains([]string{"father_handle", "mother_handle"}, field) {
			continue
		}
		if kind == resource.Families && field == "type" && survivor.Str("type") == "Unknown" {
			continue
		}
		if kind == resource.Places && field == "name" {
			continue
		}
		if kind == resource.Citations && field == "confidence" {
			continue
		}
		meaningful := meaningfulMergeValue(other[field])
		if kind == resource.People && field == "gender" {
			meaningful = other.Str(field) != "2"
		}
		if !reflect.DeepEqual(other[field], survivor[field]) && meaningful {
			discarded = append(discarded, field)
		}
	}
	return discarded
}

// checkPersonMerge blocks merges that would duplicate external identities,
// invalidate a family's parents or lose vital selections.
func checkPersonMerge(plan *planmodel.MergePlan) error {
	kind := resource.People
	survivor, other := plan.Survivor.Str("handle"), plan.Other.Str("handle")
	plan.Arguments["family_merger"] = false
	combined, err := resource.Clone(plan.Survivor)
	if err != nil {
		return err
	}
	ids, err := resource.PersonExternalIdentities(plan.Other)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := resource.AddPersonExternalIdentity(combined, id); err != nil {
			plan.Blockers = append(plan.Blockers, err.Error())
		}
	}
	for _, entry := range plan.Incoming {
		if entry.Type != resource.Families {
			continue
		}
		record, err := resource.Clone(entry.Record)
		if err != nil {
			return err
		}
		resource.RedirectReferences(record, kind, other, survivor)
		if err := resource.ValidateFamilyParents(record); err != nil {
			plan.Blockers = append(plan.Blockers, err.Error())
		}
	}
	plan.Vitals, err = mergeVitalSelections(plan.Survivor, plan.Other)
	if err != nil {
		plan.Blockers = append(plan.Blockers, err.Error())
	}
	for _, vital := range plan.Vitals {
		if vital.Conflict {
			plan.Discarded = append(plan.Discarded, vital.Field)
		}
	}
	if mergeMayNeedVitalCorrection(*plan) {
		plan.Blockers = append(plan.Blockers, "native person merge cannot select an inherited vital reference already linked to an unset survivor, and typed person PUT cannot preserve arbitrary vital choices; no merge can be sent")
	}
	return nil
}

// checkFamilyMerge selects the merged parents and blocks conflicting child
// relationships and parents.
func checkFamilyMerge(plan *planmodel.MergePlan) {
	for _, first := range resource.List(plan.Survivor["child_ref_list"]) {
		for _, second := range resource.List(plan.Other["child_ref_list"]) {
			if first.Str("ref") != second.Str("ref") {
				continue
			}
			for _, relationship := range []string{"frel", "mrel"} {
				if !reflect.DeepEqual(first[relationship], second[relationship]) {
					plan.Blockers = append(plan.Blockers, "child "+first.Str("ref")+" has conflicting "+relationship+"; resolve relationship evidence before merging")
				}
			}
		}
	}
	for _, field := range []string{"father_handle", "mother_handle"} {
		first, second := plan.Survivor.Str(field), plan.Other.Str(field)
		if first != "" && second != "" && first != second {
			plan.Blockers = append(plan.Blockers, field+" differs; review and merge parent people explicitly before merging families")
			continue
		}
		selected := first
		if selected == "" {
			selected = second
		}
		if selected != "" && field == "father_handle" {
			plan.Arguments["phoenix_father_handle"] = selected
		} else if selected != "" {
			plan.Arguments["phoenix_mother_handle"] = selected
		}
		for _, family := range []resource.Object{plan.Survivor, plan.Other} {
			for _, child := range resource.List(family["child_ref_list"]) {
				if selected != "" && child.Str("ref") == selected {
					plan.Blockers = append(plan.Blockers, "selected parent is a child in a merge candidate")
				}
			}
		}
	}
}

// checkMediaMerge records the survivor's original and blocks merging
// different files.
func checkMediaMerge(ctx context.Context, client *gramps.Client, plan *planmodel.MergePlan) error {
	first, err := resource.MediaOriginalDigest(ctx, client, plan.Survivor.Str("handle"))
	if err != nil {
		return err
	}
	second, err := resource.MediaOriginalDigest(ctx, client, plan.Other.Str("handle"))
	if err != nil {
		return err
	}
	plan.Media = &first
	if first != second {
		plan.Blockers = append(plan.Blockers, "media originals differ; retain separate evidence files")
	}
	return nil
}

func meaningfulMergeValue(value any) bool {
	switch value := value.(type) {
	case nil:
		return false
	case string:
		return value != ""
	case map[string]any:
		for key, item := range value {
			if key != "_class" && key != "sortval" && meaningfulMergeValue(item) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range value {
			if meaningfulMergeValue(item) {
				return true
			}
		}
		return false
	case bool:
		return value
	default:
		return fmt.Sprint(value) != "0"
	}
}
