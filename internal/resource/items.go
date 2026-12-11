package resource

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func itemSchema(kind Type, path string) (*schema.Node, error) {
	root, err := WritablePath(kind, path)
	if err != nil {
		return nil, err
	}
	if root.Type != "array" {
		return nil, fault.InvalidInput(fmt.Errorf("%s must be an object list", path))
	}
	item, err := schema.Resolve(root.Items)
	if err != nil {
		return nil, fault.InvalidInput(err)
	}
	if item.Type != "object" {
		return nil, fault.InvalidInput(fmt.Errorf("%s contains %s values; use --add/--remove for handle lists", path, item.Type))
	}
	return item, nil
}

// PreparedItemPatch owns validated, unresolved changes to one object-list item.
type PreparedItemPatch struct {
	value  Object
	schema *schema.Node
	target Type
}

func PrepareItemPatch(kind Type, list string, input Object, sets []string) (PreparedItemPatch, error) {
	item, err := itemSchema(kind, list)
	if err != nil {
		return PreparedItemPatch{}, err
	}
	value, err := mutationPatchSchema(kind, item, input, nil, sets, list+"[].")
	target, _ := LinkListTarget(list[strings.LastIndexByte(list, '.')+1:])
	return PreparedItemPatch{value: value, schema: item, target: target}, err
}

func (p PreparedItemPatch) Apply(ctx context.Context, lookup *Lookup, before Object) (Object, error) {
	patch, err := Clone(p.value)
	if err != nil {
		return nil, err
	}
	if err := ResolveReferences(ctx, lookup, patch, p.target); err != nil {
		return nil, err
	}
	after, err := Clone(before)
	if err != nil {
		return nil, err
	}
	mergePatch(map[string]any(after), map[string]any(patch))
	if err := preserveReferenceFields(before, after, patch, ""); err != nil {
		return nil, err
	}
	if err := validateChangedDates(p.schema, map[string]any(after), map[string]any(patch)); err != nil {
		return nil, err
	}
	if field, err := missingField(map[string]any(before), map[string]any(after), "", p.schema); err != nil {
		return nil, err
	} else if field != "" {
		return nil, fmt.Errorf("item replacement omitted stored field %s; preserve retained metadata", field)
	}
	return after, nil
}

// ItemSelector hashes only the owned item, never the enclosing array position.
func ItemSelector(item Object) (string, error) {
	digest, err := Digest(item)
	if err != nil {
		return "", err
	}
	return "sha256:" + digest, nil
}
func ValidateItemSelector(selector string) error {
	encoded, ok := strings.CutPrefix(selector, "sha256:")
	decoded, err := hex.DecodeString(encoded)
	if !ok || err != nil || len(decoded) != sha256.Size || encoded != strings.ToLower(encoded) {
		return fault.InvalidInput(fmt.Errorf("--select requires a sha256: selector from TYPE items ID --list PATH"))
	}
	return nil
}

func Items(kind Type, record Object, path string) ([]Object, error) {
	if _, err := itemSchema(kind, path); err != nil {
		return nil, err
	}
	parent, key, err := record.parent(path, false)
	if err != nil {
		return nil, err
	}
	items, _, err := parent.ObjectsField(key)
	return items, err
}

// EditSelectedItem updates the unique match for a validated list and selector.
// The transform receives a borrowed item and returns its replacement. A nil
// transform removes the selected item.
func EditSelectedItem(record Object, path, selector string, transform func(Object) (Object, error)) error {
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
	list, _ := parent[key].([]any)
	if transform == nil {
		parent[key] = slices.Delete(list, index, index+1)
		return nil
	}
	after, err := transform(items[index])
	if err != nil {
		return err
	}
	list[index] = map[string]any(after)
	return nil
}

func selectedItemIndex(items []Object, path, selector string) (int, error) {
	index := -1
	for i, item := range items {
		hash, err := ItemSelector(item)
		if err != nil {
			return -1, err
		}
		if hash == selector {
			if index >= 0 {
				return -1, fault.Ambiguous(fmt.Errorf("selector matches identical duplicate items in %s; disambiguate the record first", path))
			}
			index = i
		}
	}
	if index < 0 {
		return -1, fault.StaleReview(fmt.Errorf("item selector is stale or missing in %s; read TYPE items again and review the current item", path))
	}
	return index, nil
}
