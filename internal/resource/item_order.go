package resource

import (
	"context"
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

func (p ItemPosition) validate() error {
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

// itemInsertion admits the repeated value objects without reciprocal or vital
// indexes. Reference-list additions keep their existing dedicated workflows.
func itemInsertion(kind Type, path string, input Object, sets []string) (Object, error) {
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

// ItemOrderFunc applies a prepared insertion or move to a fresh record.
type ItemOrderFunc func(context.Context, *Lookup, Object) error

// PrepareItemInsertion owns the validated item and resolves its references
// against the current tree each time it is applied.
func PrepareItemInsertion(kind Type, path string, input Object, sets []string, position ItemPosition) (ItemOrderFunc, error) {
	item, err := itemInsertion(kind, path, input, sets)
	if err != nil {
		return nil, err
	}
	if err := position.validate(); err != nil {
		return nil, err
	}
	return func(ctx context.Context, lookup *Lookup, record Object) error {
		value, err := Clone(item)
		if err != nil {
			return err
		}
		if err := ResolveReferences(ctx, lookup, value, Type{}); err != nil {
			return err
		}
		return insertItem(record, path, value, position)
	}, nil
}

func insertItem(record Object, path string, item Object, position ItemPosition) error {
	if record == nil {
		return fmt.Errorf("item insertion requires a record")
	}
	parent, key, err := record.parent(path, false)
	if err != nil {
		return err
	}
	items, _, err := parent.ObjectsField(key)
	if err != nil {
		return err
	}
	index, err := position.index(items, path)
	if err != nil {
		return err
	}
	// Missing optional object ancestors are created only after all validation.
	if parent == nil {
		parent, key, err = record.parent(path, true)
		if err != nil {
			return err
		}
	}
	list, _ := parent[key].([]any)
	parent[key] = slices.Insert(slices.Clone(list), index, any(map[string]any(item)))
	return nil
}

// PrepareItemMove validates the requested order. Both selectors must still
// match the stored objects when applied; their fields are kept as stored.
func PrepareItemMove(kind Type, path, selector string, position ItemPosition) (ItemOrderFunc, error) {
	if _, err := itemSchema(kind, path); err != nil {
		return nil, err
	}
	if path == "event_ref_list" {
		return nil, fault.InvalidInput(fmt.Errorf("event reordering requires %s sort-events to preserve vital indexes", kind.Name))
	}
	if err := ValidateItemSelector(selector); err != nil {
		return nil, err
	}
	if err := position.validate(); err != nil {
		return nil, err
	}
	if position.Before == "" && position.After == "" {
		return nil, fault.InvalidInput(fmt.Errorf("moving an item requires --before or --after with a reviewed selector"))
	}
	return func(_ context.Context, _ *Lookup, record Object) error {
		return moveItem(record, path, selector, position)
	}, nil
}

func moveItem(record Object, path, selector string, position ItemPosition) error {
	parent, key, err := record.parent(path, false)
	if err != nil {
		return err
	}
	items, _, err := parent.ObjectsField(key)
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
	list, _ := parent[key].([]any)
	if destination > index {
		destination--
	}
	value := list[index]
	list = slices.Delete(slices.Clone(list), index, index+1)
	parent[key] = slices.Insert(list, destination, value)
	return nil
}
