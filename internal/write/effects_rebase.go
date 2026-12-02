package write

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// personMaintenance are the person fields the server maintains when a family
// or event write changes their links (pinned gramps-web-api
// api/resources/util.py:1453,1912 add_family_update_refs and
// update_family_update_refs, and set_birth_death_index at 1870). They have the same form in native and rendered
// records.
var personMaintenance = []string{"birth_ref_index", "death_ref_index", "family_list", "parent_family_list"}

// RebaseEffect carries a person's server-maintained fields and change stamp
// from a native effect into a later write's original and planned states. Any
// other change, or an original that differs from the effect's old state, is
// stale.
func RebaseEffect(before, after resource.Object, effect planmodel.RecordEffect) (resource.Object, resource.Object, error) {
	if effect.Unknown || effect.Type != resource.People || effect.Before == nil || effect.After == nil || before.Str("handle") != effect.Handle {
		return before, after, nil
	}
	// Change stamps have one-second resolution, so a maintenance effect can
	// keep the stamp; the effect is applied only when its values are too.
	changes := changedValues(effect.Before, effect.After)
	applied := reflect.DeepEqual(before["change"], effect.After["change"])
	for key, value := range changes {
		if key != "_class" && key != "change" && !reflect.DeepEqual(before[key], value) {
			applied = false
		}
	}
	if applied {
		return before, after, nil
	}
	expected, err := resource.Clone(before)
	if err != nil {
		return nil, nil, err
	}
	wanted, err := resource.Clone(after)
	if err != nil {
		return nil, nil, err
	}
	for key, value := range changes {
		if key == "_class" || key == "change" {
			continue
		}
		if !slices.Contains(personMaintenance, key) {
			return nil, nil, fault.StaleReview(fmt.Errorf("native person effect changed %s outside automatic relationship maintenance; inspect %s before continuing", resource.People.Kind().FieldLabel(key), effect.Handle))
		}
		if !reflect.DeepEqual(expected[key], effect.Before[key]) {
			return nil, nil, fault.StaleReview(fmt.Errorf("person %s prior %s differs from native old state", effect.Handle, resource.People.Kind().FieldLabel(key)))
		}
		if (key == "family_list" || key == "parent_family_list") && !reflect.DeepEqual(expected[key], wanted[key]) && !reflect.DeepEqual(value, wanted[key]) {
			return nil, nil, fault.StaleReview(fmt.Errorf("person %s has overlapping planned and native edits to %s; inspect relationships before continuing", effect.Handle, resource.People.Kind().FieldLabel(key)))
		}
		if reflect.DeepEqual(expected[key], wanted[key]) {
			wanted[key] = value
		}
		expected[key] = value
	}
	expected["change"], wanted["change"] = effect.After["change"], effect.After["change"]
	return expected, wanted, nil
}

// personSteps indexes the only pending updates that Gramps relationship
// maintenance can change. Step numbers for each person are in dispatch order.
type personSteps map[string][]int

func pendingPersonSteps(steps []Step) personSteps {
	pending := personSteps{}
	for i, step := range steps {
		if step.Type == resource.People && step.Before != nil {
			handle := step.Before.Str("handle")
			pending[handle] = append(pending[handle], i)
		}
	}
	return pending
}

func (pending personSteps) rebase(steps []Step, start int, effects []planmodel.RecordEffect) error {
	for _, effect := range effects {
		if effect.Type != resource.People {
			continue
		}
		indexes := pending[effect.Handle]
		first, _ := slices.BinarySearch(indexes, start)
		for _, i := range indexes[first:] {
			step := &steps[i]
			before, after, err := RebaseEffect(step.Before, step.After, effect)
			if err != nil {
				return err
			}
			step.Before, step.After = before, after
		}
	}
	return nil
}
