package resource

import (
	"fmt"
	"maps"
	"slices"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func normalizeReadableInput(raw *schema.Node, value any, path string, kind Type) (any, error) {
	s, err := schema.Resolve(raw)
	if err != nil {
		return nil, err
	}
	if text, ok := value.(string); ok {
		if s.Name == "Date" {
			date, err := dates.ParseDate(text)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			return date, nil
		}
		if number, ok := schema.ReadableInteger(kind.Kind(), path, text); ok {
			return number, nil
		}
	}
	switch object := value.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(object)) {
			item := object[key]
			if property := s.Properties[key]; property != nil {
				field := key
				if path != "" {
					field = path + "." + key
				}
				object[key], err = normalizeReadableInput(property, item, field, kind)
				if err != nil {
					return nil, err
				}
			}
		}
	case []any:
		if s.Items != nil {
			for i, item := range object {
				object[i], err = normalizeReadableInput(s.Items, item, fmt.Sprintf("%s[%d]", path, i), kind)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return value, nil
}

func validateChangedDates(raw *schema.Node, actual, patch any) error {
	s, err := schema.Resolve(raw)
	if err != nil {
		return err
	}
	if s.Name == "Date" {
		if date, ok := actual.(map[string]any); ok {
			return dates.ValidateDate(date)
		}
	}
	switch supplied := patch.(type) {
	case map[string]any:
		stored, _ := actual.(map[string]any)
		for _, key := range slices.Sorted(maps.Keys(supplied)) {
			if property := s.Properties[key]; property != nil {
				if err := validateChangedDates(property, stored[key], supplied[key]); err != nil {
					return fmt.Errorf("%s: %w", key, err)
				}
			}
		}
	case []any:
		stored, _ := actual.([]any)
		for i, item := range supplied {
			if i < len(stored) && s.Items != nil {
				if err := validateChangedDates(s.Items, stored[i], item); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
