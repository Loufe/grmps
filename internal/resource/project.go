package resource

import (
	"fmt"
	"strings"
)

// Project retains object paths, applying a nested path to every array item.
// Projection preserves array order, nulls and empty collections.
func Project(record Object, fields []string) (Object, error) {
	if len(fields) == 0 {
		return Clone(record)
	}
	tree := map[string]any{}
	for _, field := range fields {
		node := tree
		parts := strings.Split(field, ".")
		for i, part := range parts {
			if part == "" || strings.ContainsAny(part, "[]/\\") {
				return nil, fmt.Errorf("invalid projection field %q; use dot-separated object fields", field)
			}
			if i == len(parts)-1 {
				node[part] = nil
				break
			}
			if child, ok := node[part]; ok && child == nil {
				break
			}
			if node[part] == nil {
				node[part] = map[string]any{}
			}
			node = node[part].(map[string]any)
		}
	}
	value, err := projectValue(map[string]any(record), tree)
	if err != nil {
		return nil, err
	}
	return Object(value.(map[string]any)), nil
}
func projectValue(value any, fields map[string]any) (any, error) {
	switch value := value.(type) {
	case nil:
		return nil, nil
	case Object:
		return projectValue(map[string]any(value), fields)
	case map[string]any:
		out := map[string]any{}
		for key, sub := range fields {
			item, present := value[key]
			if !present {
				continue
			}
			if sub == nil {
				out[key] = item
				continue
			}
			child, err := projectValue(item, sub.(map[string]any))
			if err != nil {
				return nil, fmt.Errorf("projection %s: %w", key, err)
			}
			out[key] = child
		}
		return out, nil
	case []any:
		out := []any{}
		for _, item := range value {
			child, err := projectValue(item, fields)
			if err != nil {
				return nil, err
			}
			out = append(out, child)
		}
		return out, nil
	case []Object:
		out := []any{}
		for _, item := range value {
			child, err := projectValue(item, fields)
			if err != nil {
				return nil, err
			}
			out = append(out, child)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("cannot select a child field of a scalar")
	}
}
