package resource

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/resource/schema"
)

// ValidateNativeState checks protocol states without mutation restrictions. It requires native class annotations and preserves unknown fields for verification.
func ValidateNativeState(kind Type, state Object) error {
	s, err := schema.Record(kind.Kind())
	if err != nil {
		return err
	}
	return validateNativeState(kind, s, map[string]any(state), "")
}

func validateNativeState(kind Type, raw *schema.Node, value any, path string) error {
	s, err := schema.Resolve(raw)
	if err != nil {
		return err
	}
	if value == nil {
		if s.Nullable || s.Type == "" || strings.HasSuffix(path, ".rect") || strings.HasSuffix(path, ".father_handle") || strings.HasSuffix(path, ".mother_handle") || strings.HasSuffix(path, ".famc") {
			return nil
		}
		return fmt.Errorf("native state %s cannot be null", path)
	}
	if object, ok := value.(map[string]any); ok && strings.HasSuffix(Object(object).Str("_class"), "Type") {
		return validateNativeEnum(object, path)
	}
	invalid := func() error { return fmt.Errorf("native state %s must be %s", path, s.Type) }
	switch s.Type {
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return invalid()
		}
		return validateNativeObject(kind, s, object, path)
	case "array":
		list, ok := value.([]any)
		if !ok {
			return invalid()
		}
		for i, item := range list {
			if err := validateNativeState(kind, s.Items, item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case "string":
		if _, ok := value.(string); !ok {
			return invalid()
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return invalid()
		}
	case "integer", "number":
		number, ok := value.(json.Number)
		if !ok {
			return invalid()
		}
		if s.Type == "integer" {
			if _, err := number.Int64(); err != nil {
				return invalid()
			}
		}
	}
	return nil
}

func validateNativeEnum(object map[string]any, path string) error {
	number, ok := object["value"].(json.Number)
	if !ok {
		return fmt.Errorf("native enum %s requires an exact value", path)
	}
	if _, err := number.Int64(); err != nil {
		return fmt.Errorf("native enum %s requires an integer value", path)
	}
	if _, ok := object["string"].(string); !ok {
		return fmt.Errorf("native enum %s requires its custom string", path)
	}
	return nil
}

func validateNativeObject(kind Type, node *schema.Node, object map[string]any, path string) error {
	if _, exists := object["_object"]; exists {
		return fmt.Errorf("native state %s must not include _object", path)
	}
	if class := schema.NativeClass(kind.Kind(), node.Name); node.Name != "" && object["_class"] != class {
		return fmt.Errorf("native state %s requires _class %s", path, class)
	}
	for _, field := range slices.Sorted(maps.Keys(object)) {
		property, known := node.Properties[field]
		if !known || field == "_class" {
			continue
		}
		if err := validateNativeState(kind, property, object[field], path+"."+field); err != nil {
			return err
		}
	}
	return nil
}
