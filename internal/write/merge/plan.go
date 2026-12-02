package merge

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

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
	plan := planmodel.MergePlan{Type: kind, Server: server, Tree: tree, Incoming: []planmodel.MergeIncoming{}, VitalShifts: []planmodel.MergeVitalShift{}, Discarded: []string{}, Blockers: []string{}, Arguments: resource.Object{}}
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
	if kind == resource.Families {
		// The chosen parents are committed too, so select them first.
		checkFamilyMerge(&plan)
	}
	if plan.Incoming, err = mergeIncoming(ctx, client, lookup, plan); err != nil {
		return plan, err
	}
	plan.Discarded = discardedMergeFields(kind, plan.Survivor, plan.Other)
	switch kind {
	case resource.People:
		err = checkPersonMerge(ctx, client, &plan)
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

// Committed decides which records besides the candidates merging plan.Other
// into plan.Survivor commits, from backlinks, the records referencing the
// removed record when the merge runs, each mapped through resolve when it is
// not nil. Every Gramps merge query commits the survivor after
// phoenix.merge(titanic), then each record referencing the removed record,
// and removes the other, in one transaction. Most commit each record
// find_backlink_handles(old_handle) returns (pinned Gramps
// gramps/gen/merge/mergeeventquery.py:59-98, mergeplacequery.py:60-95,
// mergesourcequery.py:61-81, mergecitationquery.py:70-125,
// mergerepositoryquery.py:59-79, mergemediaquery.py:59-104,
// mergenotequery.py:68-122); the person and family queries filter those
// backlinks to Person and Note records and reach the families and children
// referencing the removed record through separate loops
// (mergepersonquery.py:149-207, mergefamilyquery.py:194-223), and a family
// merge also commits its chosen father and mother. A record referencing only
// the survivor is never committed. The references are distinct and in type
// and handle order.
func Committed(plan planmodel.MergePlan, backlinks []resource.Reference, resolve func(resource.Reference) resource.Reference) []resource.Reference {
	refs := slices.Clone(backlinks)
	for _, field := range []string{"phoenix_father_handle", "phoenix_mother_handle"} {
		if parent := plan.Arguments.Str(field); parent != "" {
			refs = append(refs, resource.Reference{Type: resource.People, Handle: parent})
		}
	}
	candidates := []resource.Reference{{Type: plan.Type, Handle: plan.Survivor.Str("handle")}, {Type: plan.Type, Handle: plan.Other.Str("handle")}}
	committed := []resource.Reference{}
	for _, ref := range refs {
		if resolve != nil {
			ref = resolve(ref)
		}
		if !slices.Contains(candidates, ref) && !slices.Contains(committed, ref) {
			committed = append(committed, ref)
		}
	}
	slices.SortFunc(committed, func(a, b resource.Reference) int {
		return cmp.Or(a.Type.Compare(b.Type), strings.Compare(a.Handle, b.Handle))
	})
	return committed
}

// mergeIncoming reads the records the merge commits besides the candidates,
// with the paths that reference the removed record.
func mergeIncoming(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, plan planmodel.MergePlan) ([]planmodel.MergeIncoming, error) {
	kind, other := plan.Type, plan.Other.Str("handle")
	backlinks, err := resource.Incoming(ctx, client, kind, other)
	if err != nil {
		return nil, err
	}
	refs := Committed(plan, backlinks, nil)
	if err := lookup.BatchReferences(ctx, refs); err != nil {
		return nil, err
	}
	entries := []planmodel.MergeIncoming{}
	for _, ref := range refs {
		record, err := lookup.ByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return nil, err
		}
		paths := resource.ReferenceLocations(record, kind, other)
		if len(paths) == 0 && slices.Contains(backlinks, ref) {
			return nil, fmt.Errorf("cannot locate authoritative backlink in %s %s; no merge sent", ref.Type.Singular, ref.Handle)
		}
		entries = append(entries, planmodel.MergeIncoming{Type: ref.Type, Record: record, Paths: paths})
	}
	return entries, nil
}

// combinedFields names the survivor's fields a pinned Gramps merge sets from
// both candidates instead of keeping the survivor's value, each with whether
// it takes the other's value: privacy is private if either is
// (gramps/gen/lib/privacybase.py:84-91, called by every primary object's
// merge, such as person.py:610 and note.py:255), a family of Unknown type
// takes the other's type (family.py:445-446) and a citation takes whichever
// confidence comes first in level_priority [0, 4, 1, 3, 2]
// (citation.py:318-324).
func combinedFields(kind resource.Type, survivor, other resource.Object) map[string]bool {
	fields := map[string]bool{"private": other["private"] == true}
	switch {
	case kind == resource.Families && survivor.Str("type") == "Unknown":
		fields["type"] = true
	case kind == resource.Citations:
		priority := []string{"0", "4", "1", "3", "2"}
		first, second := slices.Index(priority, survivor.Str("confidence")), slices.Index(priority, other.Str("confidence"))
		fields["confidence"] = second >= 0 && second < first
	}
	return fields
}

// discardedMergeFields lists the other candidate's meaningful fields that the
// native merge replaces with the survivor's value.
func discardedMergeFields(kind resource.Type, survivor, other resource.Object) []string {
	discarded, combined := []string{}, combinedFields(kind, survivor, other)
	for _, field := range slices.Sorted(maps.Keys(other)) {
		if _, ok := combined[field]; ok || slices.Contains(schema.ServerManaged, field) || field == "_class" || slices.Contains(Lists[kind], field) {
			continue
		}
		if kind == resource.People && slices.Contains([]string{"primary_name", "birth_ref_index", "death_ref_index"}, field) {
			continue
		}
		if kind == resource.Families && slices.Contains([]string{"father_handle", "mother_handle"}, field) {
			continue
		}
		if kind == resource.Places && field == "name" {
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
// invalidate the parents of a family referencing the removed person or lose
// vital selections, and notes whether the removed person is the home person,
// which the merge moves to the survivor (pinned Gramps
// gramps/gen/merge/mergepersonquery.py:200-205).
func checkPersonMerge(ctx context.Context, client *gramps.Client, plan *planmodel.MergePlan) error {
	metadata, err := endpoint.ServerMetadata(ctx, client)
	if err != nil {
		return err
	}
	plan.HomePerson = metadata.Str("default_person") == plan.Other.Str("handle")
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
			plan.Blockers = append(plan.Blockers, resource.Families.Kind().FieldLabel(field)+" differs; review and merge parent people explicitly before merging families")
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
