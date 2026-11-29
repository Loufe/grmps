package schema

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/fault"
)

// GenderNames lists native Person gender codes 0-3 in order.
var GenderNames = []string{"female", "male", "unknown", "other"}

// ConfidenceNames lists native Citation confidence codes 0-4 in order.
var ConfidenceNames = []string{"very low", "low", "normal", "high", "very high"}

// ValidatePatch validates fields supplied by a caller, never an untouched
// stored record, in a patch already normalized to decoded JSON values.
func ValidatePatch(kind Kind, patch map[string]any) error {
	s, err := Record(kind)
	if err != nil {
		return fault.InvalidInput(err)
	}
	return fault.InvalidInput(Validate(kind, s, patch, ""))
}

// Validate checks only what the server cannot: fields owned by a dedicated
// workflow or the server, input the server silently drops or coerces, the
// native date tuple and the note format code. The server rejects unknown keys,
// wrong JSON types, nulls and out-of-range codes itself with a 400
// (gramps-web-api v3.26.1 api/resources/util.py:1627 validate_object_dict).
func Validate(t Kind, raw *Node, value any, path string) error {
	s, err := Resolve(raw)
	if err != nil {
		return err
	}
	if s.ReadOnly || Workflow(t, path) != "" {
		return fmt.Errorf("%s is protected in generic mutations; use its dedicated workflow", path)
	}
	switch value := value.(type) {
	case map[string]any:
		if s.Type != "object" && s.Type != "" {
			// A native type object without _class reaches Gramps unchecked and
			// fails with a 500, which reads as a possibly committed write
			// (util.py:1754,1762,1770 keep it; 1614 checks only a string _class).
			return fmt.Errorf("%s must be a %s, not an object", path, s.Type)
		}
		return validateObject(t, s, value, path)
	case []any:
		if s.Type != "array" {
			return nil
		}
		for i, item := range value {
			if err := Validate(t, s.Items, item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case json.Number:
		if s.Type == "integer" && strings.ContainsAny(value.String(), ".eE") {
			// jsonschema accepts integral floats such as 1.0 as integers, and
			// the server then stores the float (util.py:1668).
			return fmt.Errorf("%s must be an integer", path)
		}
		// Gramps 6.0.8 note.py advertises format as an unbounded integer.
		if t.Name == "notes" && path == "format" {
			if code, err := value.Int64(); err == nil && (code < 0 || code > 1) {
				return fmt.Errorf("%s must be between 0 and 1", path)
			}
		}
	}
	return nil
}

func validateObject(t Kind, s *Node, object map[string]any, path string) error {
	if s.Type != "object" {
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(object)) {
		field := key
		if path != "" {
			field = path + "." + key
		}
		if key == "complete" {
			// The server drops a scalar complete at any level, including
			// Family complete, which no advertised schema lists (util.py:1647,1784).
			return fmt.Errorf("%s is not stored by the server; it would be silently discarded", field)
		}
		if s.Name == "Date" && key == "year" && !echoedYear(object) {
			// The server drops the computed Date.year (util.py:1541,1731).
			return fmt.Errorf("%s is computed from dateval and not stored; set dateval or a readable date", field)
		}
		property, known := s.Properties[key]
		if !known {
			continue
		}
		if want, cleared := clearedByServer(key, property, object[key]); cleared {
			// The server turns any falsy rect or famc into null before checking
			// types, so false, 0 or a misplaced "" would clear it (util.py:1771).
			return fmt.Errorf("%s must be a %s or null; the server would clear it", field, want)
		}
		if err := Validate(t, property, object[key], field); err != nil {
			return err
		}
	}
	if s.Name == "Date" {
		if err := dates.ValidateTuple(object); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

// clearedByServer reports a wrongly typed rect or famc, returning the type the
// schema expects.
func clearedByServer(key string, property *Node, value any) (string, bool) {
	if key != "rect" && key != "famc" || value == nil {
		return "", false
	}
	s, err := Resolve(property)
	if err != nil {
		return "", false
	}
	switch value.(type) {
	case string:
		return s.Type, s.Type != "string"
	case []any:
		return s.Type, s.Type != "array"
	}
	return s.Type, true
}

// echoedYear accepts a Date.year read back with its record: one equal to the
// year in the same object's dateval.
func echoedYear(date map[string]any) bool {
	values, _ := date["dateval"].([]any)
	year, ok := date["year"].(json.Number)
	if !ok || len(values) < 3 {
		return false
	}
	stored, ok := values[2].(json.Number)
	return ok && stored.String() == year.String()
}

// mapClass maps an OpenAPI component name to its native class.
func mapClass(name string) string {
	if class, ok := map[string]string{"EventReference": "EventRef", "ChildReference": "ChildRef", "PersonReference": "PersonRef", "MediaReference": "MediaRef", "RepositoryReference": "RepoRef", "PlaceReference": "PlaceRef", "URL": "Url", "LDSOrdination": "LdsOrd"}[name]; ok {
		return class
	}
	return name
}

// IntegerLimit is the largest native code accepted at a kind's integer path.
func IntegerLimit(t Kind, path string) (int64, bool) {
	switch {
	case t.Name == "people" && path == "gender":
		return 3, true
	case t.Name == "citations" && path == "confidence":
		return 4, true
	case t.Name == "notes" && path == "format":
		return 1, true
	}
	return 0, false
}

// ReadableInteger maps a readable gender or confidence name at a kind's path
// to its native code.
func ReadableInteger(kind Kind, path, text string) (json.Number, bool) {
	text = strings.ToLower(strings.TrimSpace(text))
	if kind.Name == "people" && path == "gender" {
		code := slices.Index(GenderNames, text)
		return json.Number(strconv.Itoa(code)), code >= 0
	}
	if kind.Name == "citations" && path == "confidence" {
		for i, value := range ConfidenceNames {
			if value == text {
				return json.Number(strconv.Itoa(i)), true
			}
		}
	}
	return "", false
}

// KnownFields rejects keys a schema lacks in a local selector. Selectors match
// stored links and never reach the server, so a misspelt field would match
// nothing instead of failing.
func KnownFields(t Kind, raw *Node, value any, path string) error {
	s, err := Resolve(raw)
	if err != nil {
		return err
	}
	switch value := value.(type) {
	case map[string]any:
		if s.Type != "object" {
			return nil
		}
		for _, key := range slices.Sorted(maps.Keys(value)) {
			field := key
			if path != "" {
				field = path + "." + key
			}
			property, known := s.Properties[key]
			if key == "_class" {
				continue
			}
			if !known {
				return fmt.Errorf("unknown selector field %s in API %s", field, OpenAPIVersion)
			}
			if err := KnownFields(t, property, value[key], field); err != nil {
				return err
			}
		}
	case []any:
		if s.Type != "array" {
			return nil
		}
		for i, item := range value {
			if err := KnownFields(t, s.Items, item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}
