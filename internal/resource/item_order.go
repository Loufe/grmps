package resource

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

// ItemPosition uses reviewed item state rather than an array index. An empty
// position appends a new item; moving an existing item requires an anchor.
type ItemPosition struct {
	Before, After string
}

func (p ItemPosition) Validate() error {
	if p.Before != "" && p.After != "" {
		return fault.InvalidInput(fmt.Errorf("supply only one of --before or --after"))
	}
	for flag, selector := range map[string]string{"before": p.Before, "after": p.After} {
		if selector != "" {
			if err := ValidateItemSelector(selector); err != nil {
				return fault.InvalidInput(fmt.Errorf("--%s: %w", flag, err))
			}
		}
	}
	return nil
}

func (p ItemPosition) index(items []Object, path string) (int, error) {
	selector := p.Before
	if selector == "" {
		selector = p.After
	}
	if selector == "" {
		return len(items), nil
	}
	index, err := selectedItemIndex(items, path, selector)
	if err != nil {
		return 0, err
	}
	if p.After != "" {
		index++
	}
	return index, nil
}

// ItemInsertion admits the repeated value objects without reciprocal or vital
// indexes. Reference-list additions keep their existing dedicated workflows.
func ItemInsertion(kind Type, path string, input Object, sets []string) (Object, error) {
	s, err := itemSchema(kind, path)
	if err != nil {
		return nil, fault.InvalidInput(err)
	}
	if !slices.Contains([]string{"URL", "Address", "Surname", "PlaceName", "Location"}, s.Name) {
		return nil, fault.InvalidInput(fmt.Errorf("%s insertion supports URL, address, surname, alternate place name and alternate location lists; use the dedicated workflow for other lists", path))
	}
	item, err := mutationPatchSchema(kind, s, input, nil, sets, path+"[].")
	if err != nil {
		return nil, fault.InvalidInput(err)
	}
	if err := validateChangedDates(s, map[string]any(item), map[string]any(item)); err != nil {
		return nil, fault.InvalidInput(err)
	}
	switch s.Name {
	case "URL":
		if strings.TrimSpace(item.Str("path")) == "" {
			return nil, fault.InvalidInput(fmt.Errorf("a new URL needs a nonempty path"))
		}
	case "Surname":
		if strings.TrimSpace(item.Str("surname")) == "" {
			return nil, fault.InvalidInput(fmt.Errorf("a new surname component needs a nonempty surname"))
		}
	case "PlaceName":
		if strings.TrimSpace(item.Str("value")) == "" {
			return nil, fault.InvalidInput(fmt.Errorf("a new alternate place name needs a nonempty value"))
		}
	case "Location":
		meaningful := false
		for _, field := range []string{"street", "locality", "city", "county", "state", "country", "postal", "parish", "phone"} {
			meaningful = meaningful || strings.TrimSpace(item.Str(field)) != ""
		}
		if !meaningful {
			return nil, fault.InvalidInput(fmt.Errorf("a new alternate location needs a location field"))
		}
	case "Address":
		meaningful := item.Obj("date") != nil
		for _, field := range []string{"street", "locality", "city", "county", "state", "country", "postal", "phone"} {
			meaningful = meaningful || strings.TrimSpace(item.Str(field)) != ""
		}
		if !meaningful {
			return nil, fault.InvalidInput(fmt.Errorf("a new address needs an address field or date"))
		}
	}
	return item, nil
}

func ValidateItemMove(kind Type, path, selector string, position ItemPosition) error {
	if _, err := itemSchema(kind, path); err != nil {
		return fault.InvalidInput(err)
	}
	if path == "event_ref_list" {
		return fault.InvalidInput(fmt.Errorf("event reordering requires %s sort-events to preserve vital indexes", kind.Name))
	}
	if err := ValidateItemSelector(selector); err != nil {
		return fault.InvalidInput(err)
	}
	if err := position.Validate(); err != nil {
		return fault.InvalidInput(err)
	}
	if position.Before == "" && position.After == "" {
		return fault.InvalidInput(fmt.Errorf("moving an item requires --before or --after with a reviewed selector"))
	}
	return nil
}

// InsertItem owns its new value, preserves every surrounding object, and
// validates the anchor before changing any part of the record.
func InsertItem(kind Type, record Object, path string, value Object, position ItemPosition) error {
	if record == nil {
		return fmt.Errorf("item insertion requires a record")
	}
	item, err := ItemInsertion(kind, path, value, nil)
	if err != nil {
		return err
	}
	if err := position.Validate(); err != nil {
		return err
	}
	items, err := Items(kind, record, path)
	if err != nil {
		return err
	}
	index, err := position.index(items, path)
	if err != nil {
		return err
	}
	// Missing optional object ancestors are created only after all validation.
	parent, key, err := record.parent(path, true)
	if err != nil {
		return err
	}
	list, _, err := parent.ArrayField(key)
	if err != nil {
		return err
	}
	parent[key] = slices.Insert(slices.Clone(list), index, any(map[string]any(item)))
	return nil
}

// MoveItem changes only list order. Both selected objects must still match
// their reviewed full state; unknown fields and evidence are never rebuilt.
func MoveItem(kind Type, record Object, path, selector string, position ItemPosition) error {
	if err := ValidateItemMove(kind, path, selector, position); err != nil {
		return err
	}
	items, err := Items(kind, record, path)
	if err != nil {
		return err
	}
	index, err := selectedItemIndex(items, path, selector)
	if err != nil {
		return err
	}
	destination, err := position.index(items, path)
	if err != nil {
		return err
	}
	parent, key, err := record.parent(path, false)
	if err != nil {
		return err
	}
	list, _, err := parent.ArrayField(key)
	if err != nil {
		return err
	}
	if destination > index {
		destination--
	}
	value := list[index]
	list = slices.Delete(slices.Clone(list), index, index+1)
	parent[key] = slices.Insert(list, destination, value)
	return nil
}
