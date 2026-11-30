package resource

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// QueryOptionSchemas exposes the pinned native parameter descriptions and
// defaults, excluding browser JWT parameters. Every returned object is owned.
func QueryOptionSchemas(path, method string) ([]Object, error) {
	parameters, err := queryParameters(path, method)
	if err != nil {
		return nil, err
	}
	result := []Object{}
	for _, parameter := range parameters {
		copy, err := Clone(parameter)
		if err != nil {
			return nil, err
		}
		result = append(result, copy)
	}
	return result, nil
}

// queryParameters borrows the pinned query parameters of one operation.
func queryParameters(path, method string) ([]Object, error) {
	operation := schema.FindOperation(path, method)
	if operation == nil {
		return nil, fmt.Errorf("no %s %s parameter schema in API %s", method, path, schema.OpenAPIVersion)
	}
	result := []Object{}
	for _, native := range operation.Parameters {
		if parameter := Object(native); parameter.Str("in") == "query" && parameter.Str("name") != "jwt" {
			result = append(result, parameter)
		}
	}
	return result, nil
}

// EncodeQueryOptions encodes native query parameters, keeping exact number
// digits and joining arrays with commas. The server rejects unknown names and
// invalid values with a 422 (gramps-web-api v3.26.0 api/util.py:80-103).
// Defaults are omitted so the server remains authoritative.
func EncodeQueryOptions(options Object) (url.Values, error) {
	query := url.Values{}
	for _, key := range slices.Sorted(maps.Keys(options)) {
		value := options[key]
		if value == nil {
			return nil, fault.InvalidInput(fmt.Errorf("query option %s cannot be null; omit it to use the native default", key))
		}
		if key == "jwt" {
			// A query-string credential would reach server and proxy logs.
			return nil, fault.InvalidInput(errors.New("query option jwt is a browser download credential; grmps sends its session token in a header"))
		}
		if values, ok := value.([]string); ok {
			value = StringArray(values)
		}
		items, array := value.([]any)
		if !array {
			encoded, err := encodeQueryScalar(key, value)
			if err != nil {
				return nil, err
			}
			query.Set(key, encoded)
			continue
		}
		encoded, err := encodeQueryArray(key, items)
		if err != nil {
			return nil, err
		}
		if encoded != "" {
			query.Set(key, encoded)
		}
	}
	return query, nil
}

func encodeQueryScalar(key string, value any) (string, error) {
	switch value := value.(type) {
	case string:
		return value, nil
	case bool:
		return fmt.Sprint(value), nil
	case json.Number:
		return value.String(), nil
	}
	return "", fault.InvalidInput(fmt.Errorf("query option %s must be a string, number or boolean, or an array of them", key))
}

// encodeQueryArray joins items with commas; an empty list encodes as "" and
// is omitted.
func encodeQueryArray(key string, items []any) (string, error) {
	encoded := make([]string, len(items))
	for i, item := range items {
		text, err := encodeQueryScalar(key, item)
		if err != nil {
			return "", err
		}
		if text == "" || strings.Contains(text, ",") {
			return "", fault.InvalidInput(fmt.Errorf("query option %s needs nonempty comma-free items", key))
		}
		encoded[i] = text
	}
	return strings.Join(encoded, ","), nil
}
