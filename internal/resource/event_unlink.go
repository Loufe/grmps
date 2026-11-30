package resource

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

// DetachEvent removes a selected role and remaps primary indexes to their
// original references. Removing a selected reference is refused unless
// clearPrimary leaves that selection unset.
func DetachEvent(record Object, handle, role string, allRoles, clearPrimary bool) error {
	if handle == "" {
		return fmt.Errorf("event needs a resolved handle")
	}
	refs, _, err := record.ArrayField("event_ref_list")
	if err != nil {
		return err
	}
	retained := []any{}
	positions := map[int]int{}
	matched := 0
	for i, item := range refs {
		ref, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("stored event_ref_list[%d] is invalid", i)
		}
		if ref["ref"] == handle && (allRoles || fmt.Sprint(ref["role"]) == role) {
			matched++
			continue
		}
		positions[i] = len(retained)
		retained = append(retained, item)
	}
	if matched > 1 && !allRoles {
		return fault.Ambiguous(fmt.Errorf("multiple event references match this role; review metadata and use --all-roles to remove all references for this event"))
	}
	indices, err := PrimaryEventIndices(record, len(refs))
	if err != nil {
		return err
	}
	selections := Object{}
	for _, field := range PrimaryEventFields {
		index := indices[field]
		if index == -1 {
			continue
		}
		next, exists := positions[index]
		if !exists {
			if !clearPrimary {
				vital := strings.TrimSuffix(field, "_ref_index")
				return fmt.Errorf("detaching this event clears %s, the main %s; to keep another %s event as the main one, first select it with people attach-event --primary %s, or supply --clear-primary (clear_primary in a reconcile transfer) to leave none, which demotes the other Primary %s events to Unknown", field, vital, vital, vital, vital)
			}
			next = -1
		}
		selections[field] = json.Number(strconv.Itoa(next))
	}
	if matched == 0 {
		return nil
	}
	record["event_ref_list"] = retained
	for field, index := range selections {
		record[field] = index
	}
	return nil
}

// ClearPrimaryEvent retains all evidence, but demotes matching Primary roles
// so native person updates do not immediately select an event again.
func ClearPrimaryEvent(record Object, primary string, events map[string]Object) error {
	if primary != "birth" && primary != "death" && primary != "both" {
		return fmt.Errorf("--primary must be birth, death or both")
	}
	fields := []string{primary + "_ref_index"}
	if primary == "both" {
		fields = PrimaryEventFields
	}
	refs, _, err := record.ObjectsField("event_ref_list")
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if ref.Str("role") != "Primary" {
			continue
		}
		event, ok := events[ref.Str("ref")]
		if !ok {
			return fmt.Errorf("missing event %s while clearing primary selection", ref.Str("ref"))
		}
		for _, field := range fields {
			if event.Str("type") == VitalEventType(strings.TrimSuffix(field, "_ref_index")) {
				ref["role"] = "Unknown"
			}
		}
	}
	for _, field := range fields {
		record[field] = json.Number("-1")
	}
	return nil
}
