package resource

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// Replacement decodes a PUT to a record endpoint and checks its identity.
// Other requests return a nil record. Completeness needs a fresh stored record.
func Replacement(method, path string, body []byte) (Type, Object, error) {
	if !strings.EqualFold(method, "PUT") {
		return Type{}, nil, nil
	}
	u, err := url.Parse(path)
	if err != nil {
		return Type{}, nil, err
	}
	parts := strings.Split(strings.TrimPrefix(strings.TrimPrefix(u.Path, "/"), "api/"), "/")
	t, ok := Find(parts[0])
	if len(parts) != 2 || !ok || t.Name != parts[0] || parts[1] == "" {
		return Type{}, nil, nil
	}
	var record Object
	if jsoninput.Decode(body, &record) != nil || record == nil {
		return Type{}, nil, errors.New("a record update needs a JSON object body")
	}
	handle, ok := record["handle"].(string)
	if !ok || handle == "" {
		return Type{}, nil, fmt.Errorf("PUT %s replaces the whole %s; send the complete record, including its handle (start from the get output)", u.Path, t.Singular)
	}
	if handle != parts[1] {
		return Type{}, nil, fmt.Errorf("body handle %q does not match the handle in the path %q", handle, parts[1])
	}
	return t, record, nil
}

// MissingField checks the shape of a replacement, including unknown fields.
// Values may change and lists may be explicitly cleared. Reference objects
// match by handle/ref so removing or reordering links keeps their own fields.
// Native Date.format/year are redundant response state; the writable date tuple
// and every other stored field remain required. Only schema-owned dates qualify.
func MissingField(kind Type, before, after Object) (string, error) {
	root, err := schema.Record(kind.Kind())
	if err != nil {
		return "", err
	}
	return missingField(map[string]any(before), map[string]any(after), "", root)
}

func missingField(before, after any, path string, raw *schema.Node) (string, error) {
	s, err := schema.Resolve(raw)
	if err != nil {
		return "", err
	}
	switch old := before.(type) {
	case map[string]any:
		record, ok := after.(map[string]any)
		if !ok {
			return path, nil
		}
		return missingObjectField(old, record, path, s)
	case []any:
		items, ok := after.([]any)
		if !ok {
			return path, nil
		}
		return missingListField(old, items, path, s)
	}
	return "", nil
}

func missingObjectField(old, record map[string]any, path string, s *schema.Node) (string, error) {
	for _, key := range slices.Sorted(maps.Keys(old)) {
		if key == "_class" || path == "" && (key == "change" || slices.Contains(schema.ResponseSections, key)) {
			continue
		}
		if s.Name == "Date" && (key == "format" || key == "year") {
			continue
		}
		field := key
		if path != "" {
			field = path + "." + key
		}
		value, exists := record[key]
		if !exists {
			return field, nil
		}
		if missing, err := missingField(old[key], value, field, s.Properties[key]); missing != "" || err != nil {
			return missing, err
		}
	}
	return "", nil
}

func missingListField(old, items []any, path string, s *schema.Node) (string, error) {
	for i, value := range items {
		item := fmt.Sprintf("%s[%d]", path, i)
		previous := any(nil)
		if i < len(old) {
			previous = old[i]
		}
		if record, ok := value.(map[string]any); ok {
			if retained, keyed, err := retainedListItem(old, record, item, s.Items); err != nil {
				return "", err
			} else if keyed {
				previous = nil
				if retained != nil {
					previous = retained
				}
			}
		}
		if missing, err := missingField(previous, value, item, s.Items); missing != "" || err != nil {
			return missing, err
		}
	}
	return "", nil
}

// retainedListItem finds the previous reference object a replacement item
// retains by its ref or handle, reporting whether the item has such a key.
// Repeated targets can have distinct roles and metadata, so a retained link
// matches the first candidate whose complete shape it preserves.
func retainedListItem(old []any, record map[string]any, path string, items *schema.Node) (map[string]any, bool, error) {
	for _, key := range []string{"ref", "handle"} {
		id, ok := record[key].(string)
		if !ok || id == "" {
			continue
		}
		var previous map[string]any
		for _, candidate := range old {
			object, ok := candidate.(map[string]any)
			if !ok || object[key] != id {
				continue
			}
			if previous == nil {
				previous = object
			}
			missing, err := missingField(object, record, path, items)
			if err != nil {
				return nil, true, err
			}
			if missing == "" {
				return object, true, nil
			}
		}
		return previous, true, nil
	}
	return nil, false, nil
}
