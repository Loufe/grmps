package resource

import (
	"encoding/json"
	"fmt"
)

func copyJSONValue(value any, depth int) (any, error) {
	// Match encoding/json's nesting bound and reject cyclic Go-built input.
	if depth > 10000 {
		return nil, fmt.Errorf("record exceeds JSON nesting limit (possibly cyclic)")
	}
	switch value := value.(type) {
	case nil, string, bool:
		return value, nil
	case json.Number:
		if value == "" {
			return json.Number("0"), nil // encoding/json's empty-number convention.
		}
		if !validNumber(string(value)) {
			return nil, fmt.Errorf("invalid number literal %q", string(value))
		}
		return value, nil
	case Object:
		return copyJSONValue(map[string]any(value), depth)
	case map[string]any:
		if value == nil {
			return nil, nil
		}
		copy := make(map[string]any, len(value))
		for key, child := range value {
			owned, err := copyJSONValue(child, depth+1)
			if err != nil {
				return nil, err
			}
			copy[key] = owned
		}
		return copy, nil
	case []any:
		return copyJSONArray(value, depth)
	case []Object:
		return copyJSONArray(value, depth)
	case []string:
		return copyJSONArray(value, depth)
	case []int:
		return copyJSONArray(value, depth)
	case [][]int:
		return copyJSONArray(value, depth)
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		// encoding/json supplies its exact integer and finite-float formatting;
		// canonical records already contain json.Number and avoid this path.
		body, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		return json.Number(body), nil
	default:
		return nil, fmt.Errorf("unsupported record JSON value %T", value)
	}
}

// validNumber reports whether text is exactly one JSON number, as encoding/json
// requires of a json.Number, without encoding it.
func validNumber(text string) bool {
	digits := func(i int) int {
		for i < len(text) && '0' <= text[i] && text[i] <= '9' {
			i++
		}
		return i
	}
	i := 0
	if i < len(text) && text[i] == '-' {
		i++
	}
	switch {
	case i < len(text) && text[i] == '0':
		i++
	case i < len(text) && '1' <= text[i] && text[i] <= '9':
		i = digits(i)
	default:
		return false
	}
	if i < len(text) && text[i] == '.' {
		if next := digits(i + 1); next > i+1 {
			i = next
		} else {
			return false
		}
	}
	if i < len(text) && (text[i] == 'e' || text[i] == 'E') {
		i++
		if i < len(text) && (text[i] == '+' || text[i] == '-') {
			i++
		}
		if next := digits(i); next > i {
			i = next
		} else {
			return false
		}
	}
	return i == len(text)
}

func copyJSONArray[T any](values []T, depth int) (any, error) {
	if values == nil {
		return nil, nil
	}
	copy := make([]any, len(values))
	for i, value := range values {
		owned, err := copyJSONValue(value, depth+1)
		if err != nil {
			return nil, err
		}
		copy[i] = owned
	}
	return copy, nil
}
