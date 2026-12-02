package resource

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

// VitalEventType returns the native built-in type for a vital selection.
func VitalEventType(primary string) string {
	switch primary {
	case "birth":
		return "Birth"
	case "death":
		return "Death"
	}
	return ""
}

func ValidateEventSelection(eventType, role, primary string) error {
	if strings.TrimSpace(role) == "" {
		return fault.InvalidInput(fmt.Errorf("event role cannot be empty"))
	}
	if primary == "" {
		return nil
	}
	if primary != "birth" && primary != "death" {
		return fault.InvalidInput(fmt.Errorf("primary selection must be birth or death"))
	}
	if role != "Primary" || eventType != VitalEventType(primary) {
		return fault.InvalidInput(fmt.Errorf("primary %s requires a %s event with the Primary role", primary, primary))
	}
	return nil
}

// AttachEvent appends or reuses one event reference on an owned record. Native
// person PUTs derive vital indices from reference order, so explicit selection
// promotes the selected reference while retaining every alternate and its data.
// Selecting an event the person links as Unknown, as a cleared selection
// leaves it, makes that reference Primary, keeping its evidence and adding
// the link's, instead of adding another; references with other roles are
// participations that stay.
func AttachEvent(record, event, input Object, primary string) error {
	role := input.Str("role")
	if err := ValidateEventSelection(event.Str("type"), role, primary); err != nil {
		return err
	}
	before, err := Clone(record)
	if err != nil {
		return err
	}
	link, err := Clone(input)
	if err != nil {
		return err
	}
	link["ref"] = event.Str("handle")
	if link.Str("ref") == "" {
		return fmt.Errorf("event needs a resolved handle")
	}
	promoted := false
	if primary != "" {
		if promoted, err = promoteEventReference(record, event, link); err != nil {
			return err
		}
	}
	if !promoted {
		if err := EditLink(record, LinkOperation{Path: "event_ref_list", Action: "add", Match: linkIdentity("event_ref_list", link), Value: link}); err != nil {
			return err
		}
	}
	if err := ProtectPrimaryEvents(before, record); err != nil {
		return err
	}
	if primary != "" {
		for i, ref := range List(record["event_ref_list"]) {
			if ref.Str("ref") == event.Str("handle") && ref.Str("role") == role {
				return SelectPrimaryEventReference(record, primary, i)
			}
		}
	}
	return nil
}

// promoteEventReference makes the record's one Unknown reference to event
// Primary unless the record already links the event as Primary, since only a
// Primary reference can be selected (person-primary-events server gap). The
// link's lists, such as citations, notes and attributes, join the reference's;
// any other field the link sets must agree with it.
func promoteEventReference(record, event, link Object) (bool, error) {
	refs, _, err := record.ObjectsField("event_ref_list")
	if err != nil {
		return false, err
	}
	unknown := []Object{}
	for _, ref := range refs {
		if ref.Str("ref") != link.Str("ref") {
			continue
		}
		if ref.Str("role") == "Primary" {
			return false, nil
		}
		if ref.Str("role") == "Unknown" {
			unknown = append(unknown, ref)
		}
	}
	if len(unknown) == 0 {
		return false, nil
	}
	subject := record.Str("gramps_id")
	if subject == "" {
		subject = record.Str("handle")
	}
	route := "people items " + subject + " --list event_ref_list lists the references and people edit-item " + subject + " --list event_ref_list --select SELECTOR"
	if len(unknown) > 1 {
		return false, fault.Ambiguous(fmt.Errorf("%s links event %s %d times with the Unknown role; %s --delete removes the extras", subject, event.Str("gramps_id"), len(unknown), route))
	}
	merged, err := Clone(unknown[0])
	if err != nil {
		return false, err
	}
	for _, field := range slices.Sorted(maps.Keys(link)) {
		value, current := link[field], merged[field]
		items, list := value.([]any)
		switch {
		case field == "ref" || field == "role":
		case list:
			existing, _ := current.([]any)
			for _, item := range items {
				if !slices.ContainsFunc(existing, func(known any) bool { return reflect.DeepEqual(known, item) }) {
					existing = append(existing, item)
				}
			}
			merged[field] = existing
		case current == nil:
			merged[field] = value
		case !reflect.DeepEqual(current, value):
			return false, fault.InvalidInput(fmt.Errorf("%s links event %s as Unknown with a different %s; %s changes it before the event is selected", subject, event.Str("gramps_id"), field, route))
		}
	}
	merged["role"] = "Primary"
	maps.Copy(unknown[0], merged)
	return true, nil
}

// SelectPrimaryEventReference moves a selected vital reference before earlier
// Primary references, except the other selected vital event. The remaining
// references retain their relative order and complete metadata. Both indices
// continue to point to the same references even when their positions change.
func SelectPrimaryEventReference(record Object, primary string, index int) error {
	if primary != "birth" && primary != "death" {
		return fmt.Errorf("primary selection must be birth or death")
	}
	refs, _, err := record.ObjectsField("event_ref_list")
	if err != nil {
		return err
	}
	if index < 0 || index >= len(refs) || refs[index].Str("role") != "Primary" {
		return fmt.Errorf("primary %s requires an existing Primary event reference", primary)
	}
	indices, err := PrimaryEventIndices(record, len(refs))
	if err != nil {
		return err
	}
	other := "birth_ref_index"
	if primary == "birth" {
		other = "death_ref_index"
	}
	destination := index
	for i, ref := range refs[:index] {
		if i != indices[other] && ref.Str("role") == "Primary" {
			destination = i
			break
		}
	}
	if destination != index {
		list := make([]any, 0, len(refs))
		for i := range refs {
			if i == destination {
				list = append(list, map[string]any(refs[index]))
			}
			if i != index {
				list = append(list, map[string]any(refs[i]))
			}
		}
		record["event_ref_list"] = list
		for field, selected := range indices {
			switch {
			case selected == index:
				selected = destination
			case selected >= destination && selected < index:
				selected++
			}
			if record[field] != nil {
				record[field] = json.Number(strconv.Itoa(selected))
			}
		}
	}
	record[primary+"_ref_index"] = json.Number(strconv.Itoa(destination))
	return nil
}

// PrimaryEventFields are a person's stored birth and death selections, each an
// index into its event_ref_list.
var PrimaryEventFields = []string{"birth_ref_index", "death_ref_index"}

// PrimaryEventAt names the vital, "birth" or "death", whose stored selection is
// event reference i, or "". Death wins when both select the same reference.
func PrimaryEventAt(record Object, i int) string {
	switch strconv.Itoa(i) {
	case record.Str("death_ref_index"):
		return "death"
	case record.Str("birth_ref_index"):
		return "birth"
	}
	return ""
}

// PrimaryEventIndices reads stored birth/death selections against refCount
// event references. Absent, null and -1 selections are -1.
func PrimaryEventIndices(record Object, refCount int) (map[string]int, error) {
	indices := map[string]int{}
	for _, field := range PrimaryEventFields {
		indices[field] = -1
		if record[field] == nil {
			continue
		}
		index, err := strconv.Atoi(record.Str(field))
		if err != nil || index < -1 || index >= refCount {
			return nil, fmt.Errorf("stored %s is invalid", People.Kind().FieldLabel(field))
		}
		indices[field] = index
	}
	return indices, nil
}
