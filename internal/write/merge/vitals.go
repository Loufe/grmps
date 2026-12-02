package merge

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// mergeVitalIndex returns a person's selected reference index, or -1 when unset.
func mergeVitalIndex(person resource.Object, field string) (int, error) {
	if person[field] == nil || person.Str(field) == "-1" {
		return -1, nil
	}
	index, err := strconv.Atoi(person.Str(field))
	refs, _, listErr := person.ObjectsField("event_ref_list")
	if err != nil || listErr != nil || index < 0 || index >= len(refs) || refs[index].Str("ref") == "" {
		return 0, fmt.Errorf("person %s has invalid %s; repair the selection before merging", person.Str("handle"), resource.People.Kind().FieldLabel(field))
	}
	return index, nil
}

func selectedMergeVital(person resource.Object, field string) (resource.Object, error) {
	index, err := mergeVitalIndex(person, field)
	if err != nil || index < 0 {
		return nil, err
	}
	return resource.List(person["event_ref_list"])[index], nil
}

func mergeVitalSelections(survivor, other resource.Object) ([]planmodel.MergeVital, error) {
	vitals := make([]planmodel.MergeVital, 0, 2)
	for _, field := range resource.PrimaryEventFields {
		first, err := selectedMergeVital(survivor, field)
		if err != nil {
			return nil, err
		}
		second, err := selectedMergeVital(other, field)
		if err != nil {
			return nil, err
		}
		vital := planmodel.MergeVital{Field: field, SurvivorHandle: first.Str("ref"), OtherHandle: second.Str("ref"), ChosenHandle: first.Str("ref"), ChosenFrom: "unset"}
		if vital.SurvivorHandle != "" {
			vital.ChosenFrom = "survivor"
		} else if vital.OtherHandle != "" {
			vital.ChosenHandle, vital.ChosenFrom = vital.OtherHandle, "other"
		}
		vital.Conflict = vital.SurvivorHandle != "" && vital.OtherHandle != "" && vital.SurvivorHandle != vital.OtherHandle
		vitals = append(vitals, vital)
	}
	return vitals, nil
}

// mergeMayNeedVitalCorrection reports a person merge whose selected birth or
// death comes from the other person through a reference the survivor already
// holds, which the merge would not select (server gap: merges of inherited
// vitals).
func mergeMayNeedVitalCorrection(plan planmodel.MergePlan) bool {
	for _, vital := range plan.Vitals {
		if vital.ChosenFrom != "other" {
			continue
		}
		selected, _ := selectedMergeVital(plan.Other, vital.Field)
		for _, ref := range resource.List(plan.Survivor["event_ref_list"]) {
			if ref.Str("ref") == vital.ChosenHandle && reflect.DeepEqual(ref["role"], selected["role"]) {
				return true
			}
		}
	}
	return false
}

// checkEventMerge predicts each incoming person's birth and death selections
// and blocks a merge that would move one (design.md "Person primary events").
// When the redirected selected reference collapses into an equivalent one
// (same event and role), Gramps core unsets the selection and then selects the
// first Primary reference to a Birth or Death event (pinned Gramps
// gramps/gen/lib/person.py:435-454, gramps/gen/merge/mergeeventquery.py:67-81),
// which need not be the reference the selection collapsed into.
func checkEventMerge(ctx context.Context, lookup *resource.Lookup, plan *planmodel.MergePlan) error {
	for _, entry := range plan.Incoming {
		if entry.Type != resource.People {
			continue
		}
		refs, predicted, collapsed, err := mergedEventReferences(entry.Record, plan.Other.Str("handle"), plan.Survivor.Str("handle"))
		if err != nil {
			plan.Blockers = append(plan.Blockers, err.Error())
			continue
		}
		if len(collapsed) > 0 {
			reselected, err := write.NativePrimaryIndices(ctx, lookup, resource.Object{"event_ref_list": refs})
			if err != nil {
				return err
			}
			for _, field := range resource.PrimaryEventFields {
				if at, ok := collapsed[field]; ok {
					if reselected[field] != at {
						plan.Blockers = append(plan.Blockers, fmt.Sprintf("native event merge would move person %s's selected %s from the merged reference to the first Primary %s reference; no typed operation preserves the selection; no merge can be sent", entry.Record.Str("handle"), resource.People.Kind().FieldLabel(field), field[:len(field)-len("_ref_index")]))
					}
					predicted[field] = reselected[field]
				}
			}
		}
		for _, field := range resource.PrimaryEventFields {
			if index, _ := mergeVitalIndex(entry.Record, field); predicted[field] != index {
				plan.VitalShifts = append(plan.VitalShifts, planmodel.MergeVitalShift{RecordRef: resource.RefOf(resource.People, entry.Record), Field: field, From: index, To: predicted[field]})
			}
		}
	}
	return nil
}

// mergedEventReferences predicts a person's references after core redirects
// old to survivor, removing each redirected reference equivalent to the first
// existing survivor reference and renumbering the selections after it
// (gramps/gen/lib/person.py:425-454). It returns the handle and role of each
// remaining reference, each selection's index afterwards, -1 when unset, and
// for each selection that collapsed, which core unsets, the index of the
// reference it collapsed into.
func mergedEventReferences(person resource.Object, old, survivor string) ([]any, map[string]int, map[string]int, error) {
	refs, _, err := person.ObjectsField("event_ref_list")
	if err != nil {
		return nil, nil, nil, err
	}
	selected := map[string]int{}
	for _, field := range resource.PrimaryEventFields {
		if selected[field], err = mergeVitalIndex(person, field); err != nil {
			return nil, nil, nil, err
		}
	}
	target := slices.IndexFunc(refs, func(ref resource.Object) bool { return ref.Str("ref") == survivor })
	merged, collapsed, at := []any{}, map[string]int{}, -1
	predicted := maps.Clone(selected)
	for i, ref := range refs {
		if ref.Str("ref") == old && target >= 0 && reflect.DeepEqual(ref["role"], refs[target]["role"]) {
			for _, field := range resource.PrimaryEventFields {
				if selected[field] == i {
					collapsed[field], predicted[field] = -1, -1
				} else if selected[field] > i {
					predicted[field]--
				}
			}
			continue
		}
		if i == target {
			at = len(merged)
		}
		handle := ref.Str("ref")
		if handle == old {
			handle = survivor
		}
		merged = append(merged, map[string]any{"ref": handle, "role": ref["role"]})
	}
	for field := range collapsed {
		collapsed[field] = at
	}
	return merged, predicted, collapsed, nil
}
