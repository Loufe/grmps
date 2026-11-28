package resource

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

func ItemPatch(kind Type, list string, input Object, sets []string) (Object, error) {
	item, err := itemSchema(kind, list)
	if err != nil {
		return nil, err
	}
	return mutationPatchSchema(kind, item, input, nil, sets, list+"[].")
}

func ApplyItemPatch(kind Type, list string, before, patch Object) (Object, error) {
	validated, err := ItemPatch(kind, list, patch, nil)
	if err != nil {
		return nil, err
	}
	after, err := Clone(before)
	if err != nil {
		return nil, err
	}
	mergePatch(map[string]any(after), map[string]any(validated))
	if err := preserveReferenceFields(before, after, validated, ""); err != nil {
		return nil, err
	}
	item, err := itemSchema(kind, list)
	if err != nil {
		return nil, err
	}
	if err := validateChangedDates(item, map[string]any(after), map[string]any(validated)); err != nil {
		return nil, err
	}
	if field, err := missingField(map[string]any(before), map[string]any(after), "", item); err != nil {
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

func ReplaceItem(kind Type, record Object, path, selector string, after Object, remove bool) error {
	if err := ValidateItemSelector(selector); err != nil {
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
	parent, key, err := record.parent(path, false)
	if err != nil {
		return err
	}
	list, _, err := parent.ArrayField(key)
	if err != nil {
		return err
	}
	if remove {
		list = append(list[:index], list[index+1:]...)
	} else {
		list[index] = map[string]any(after)
	}
	parent[key] = list
	return nil
}

func SelectItem(kind Type, record Object, path, selector string) (Object, error) {
	if err := ValidateItemSelector(selector); err != nil {
		return nil, err
	}
	items, err := Items(kind, record, path)
	if err != nil {
		return nil, err
	}
	index, err := selectedItemIndex(items, path, selector)
	if err != nil {
		return nil, err
	}
	return Clone(items[index])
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
