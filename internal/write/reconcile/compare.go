package reconcile

import (
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// Reconciliation preserves the user's gallery order. Only a permutation of
// complete, identical MediaRef objects is harmless; added/missing references,
// cropping, privacy, evidence and unknown metadata still participate in conflicts.
func reconciliationSnapshotDifference(expected, actual resource.Object, ignoreManaged bool) (string, error) {
	ordered, changed, err := reorderedMediaSnapshot(expected, actual)
	if err != nil {
		return "", err
	}
	// A gallery reorder updates the record's change stamp. Every other field is
	// still compared symmetrically, including unexpected fields added by a user.
	return write.SnapshotDifference(ordered, actual, ignoreManaged || changed)
}

func reorderedMediaSnapshot(expected, actual resource.Object) (resource.Object, bool, error) {
	left, leftPresent, err := expected.ObjectsField("media_list")
	if err != nil {
		return nil, false, err
	}
	right, rightPresent, err := actual.ObjectsField("media_list")
	if err != nil {
		return nil, false, err
	}
	if !leftPresent || !rightPresent || len(left) != len(right) {
		return expected, false, nil
	}
	leftKeys, err := mediaReferenceKeys(left)
	if err != nil {
		return nil, false, err
	}
	rightKeys, err := mediaReferenceKeys(right)
	if err != nil {
		return nil, false, err
	}
	if slices.Equal(leftKeys, rightKeys) {
		return expected, false, nil
	}
	slices.Sort(leftKeys)
	slices.Sort(rightKeys)
	if !slices.Equal(leftKeys, rightKeys) {
		return expected, false, nil
	}
	ordered, err := resource.Clone(expected)
	if err != nil {
		return nil, false, err
	}
	ordered["media_list"] = actual["media_list"]
	return ordered, true, nil
}

func mediaReferenceKeys(refs []resource.Object) ([]string, error) {
	keys := make([]string, len(refs))
	for i, ref := range refs {
		data, err := resource.Encode(ref)
		if err != nil {
			return nil, err
		}
		keys[i] = string(data)
	}
	return keys, nil
}

// Lost-response recovery may see the intended write with a later gallery
// reorder. Expand only native MediaRef defaults before the exact permutation
// check, retaining the existing planned-state checks for every other field.
func matchesReconciliationPlanned(expected, actual resource.Object) bool {
	if write.MatchesPlanned(expected, actual) {
		return true
	}
	expanded, err := resource.Clone(expected)
	if err != nil {
		return false
	}
	for _, ref := range resource.List(expanded["media_list"]) {
		write.SetMissing(ref, write.MediaRefDefaults())
	}
	ordered, changed, err := reorderedMediaSnapshot(expanded, actual)
	return err == nil && changed && write.MatchesPlanned(ordered, actual)
}

// Pending imports append media to existing galleries. Keep a live permutation
// of the original references ahead of the new attachments. Explicit overlapping
// planned media edits require review rather than discarding either change.
func preservePendingMediaOrder(before, after, actual resource.Object) (resource.Object, bool, error) {
	_, changed, err := reorderedMediaSnapshot(before, actual)
	if err != nil || !changed {
		return after, false, err
	}
	if field, err := reconciliationSnapshotDifference(before, actual, false); err != nil || field != "" {
		return after, false, err
	}
	ordered, err := resource.Clone(after)
	if err != nil {
		return nil, false, err
	}
	oldKeys, err := mediaReferenceKeys(resource.List(before["media_list"]))
	if err != nil {
		return nil, false, err
	}
	remaining := map[string]int{}
	for _, key := range oldKeys {
		remaining[key]++
	}
	existing := map[string][]resource.Object{}
	newRefs, retainedKeys := []resource.Object{}, []string{}
	for _, ref := range resource.List(ordered["media_list"]) {
		keys, err := mediaReferenceKeys([]resource.Object{ref})
		if err != nil {
			return nil, false, err
		}
		key := keys[0]
		if remaining[key] > 0 {
			remaining[key]--
			retainedKeys = append(retainedKeys, key)
			existing[key] = append(existing[key], ref)
		} else {
			newRefs = append(newRefs, ref)
		}
	}
	if !slices.Equal(oldKeys, retainedKeys) {
		return nil, false, fmt.Errorf("planned media edits overlap the live gallery reorder")
	}
	liveKeys, err := mediaReferenceKeys(resource.List(actual["media_list"]))
	if err != nil {
		return nil, false, err
	}
	refs := make([]any, 0, len(oldKeys)+len(newRefs))
	for _, key := range liveKeys {
		refs = append(refs, map[string]any(existing[key][0]))
		existing[key] = existing[key][1:]
	}
	for _, ref := range newRefs {
		refs = append(refs, map[string]any(ref))
	}
	ordered["media_list"] = refs
	return ordered, true, nil
}
