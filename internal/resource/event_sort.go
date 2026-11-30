package resource

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
)

// SortEventReferences reorders complete native references, never reconstructing
// evidence or matching duplicate references only by handle. Primary indices
// follow their original list entries, including explicitly unset selections.
func SortEventReferences(record Object, events map[string]Object, descending bool) ([]int, error) {
	refs, _, err := record.ObjectsField("event_ref_list")
	if err != nil {
		return nil, err
	}
	order := make([]int, len(refs))
	keys := make([]int64, len(refs))
	for i, ref := range refs {
		order[i] = i
		event, found := events[ref.Str("ref")]
		if !found || ref.Str("ref") == "" {
			return nil, fmt.Errorf("event reference %d has no complete event record", i)
		}
		date, _, err := event.ObjectField("date")
		if err != nil {
			return nil, err
		}
		if date != nil {
			if _, present := date["sortval"]; present {
				keys[i], err = strconv.ParseInt(date.Str("sortval"), 10, 64)
				if err != nil {
					return nil, fmt.Errorf("event %s has an invalid native date sort value", ref.Str("ref"))
				}
			}
		}
	}
	indices, err := PrimaryEventIndices(record, len(refs))
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(order, func(a, b int) int {
		if keys[a] == 0 && keys[b] != 0 {
			return 1
		}
		if keys[b] == 0 && keys[a] != 0 {
			return -1
		}
		result := 0
		if keys[a] < keys[b] {
			result = -1
		} else if keys[a] > keys[b] {
			result = 1
		}
		if descending {
			return -result
		}
		return result
	})
	positions := make([]int, len(order))
	result := make([]any, len(order))
	for i, old := range order {
		positions[old] = i
		result[i] = map[string]any(refs[old])
	}
	record["event_ref_list"] = result
	for field, old := range indices {
		if old >= 0 {
			record[field] = json.Number(strconv.Itoa(positions[old]))
		}
	}
	return order, nil
}
