package grampsfake

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// typeKeys hold type names that normalization turns into native type objects
// (gramps-web-api v3.26.1 api/resources/util.py:1711 fix_object_dict), as does a
// StyledTextTag name.
var typeKeys = []string{"type", "place_type", "media_type", "frel", "mrel", "role", "origintype"}

// rejection is a written record the pinned server refuses, with its status.
type rejection struct {
	status  int
	message string
}

func reject(path, format string, args ...any) *rejection {
	return &rejection{http.StatusBadRequest, path + ": " + fmt.Sprintf(format, args...)}
}

// recordChecker mirrors the pinned server's record normalization and
// validation (util.py fix_object_dict and validate_object_dict) on the embedded
// schema with its native field differences. It rejects unknown keys, wrong
// JSON types, nulls, out-of-range codes, references without a target and date
// tuples shorter than their modifier needs. Like the server, it accepts what
// normalization drops or clears and what validation leaves unchecked, which
// schema.Validate refuses client-side: a scalar complete, Date.year, a falsy
// rect, famc or parent handle, a null date, integral floats for integers, any
// note format and longer or mistyped dateval values. known holds the
// CLASS.key fields that seeded records carry beyond the pinned schema; they
// model a newer server's fields, which it accepts on write.
type recordChecker struct {
	kind  resource.Type
	known map[string]bool
}

func resolve(node *schema.Node) *schema.Node {
	resolved, err := schema.Resolve(node)
	if err != nil {
		panic(err) // The embedded schema resolves.
	}
	return resolved
}

func (c recordChecker) root() *schema.Node {
	root, err := schema.Record(c.kind.Kind())
	if err != nil {
		panic(err)
	}
	return root
}

// learn records the fields a seeded record carries beyond the pinned schema.
func (c recordChecker) learn(node *schema.Node, value any) {
	s := resolve(node)
	switch value := value.(type) {
	case map[string]any:
		if s.Type != "object" {
			return
		}
		class := schema.NativeClass(c.kind.Kind(), s.Name)
		for key, item := range value {
			if property, found := s.Properties[key]; found {
				c.learn(property, item)
			} else {
				c.known[class+"."+key] = true
			}
		}
	case []any:
		if s.Type == "array" {
			for _, item := range value {
				c.learn(s.Items, item)
			}
		}
	}
}

// check validates a record whose root _class the endpoint has checked.
func (c recordChecker) check(record resource.Object) *rejection {
	return c.object(c.root(), record, "$")
}

// accepted answers the server's error when it would reject a written record;
// what names the payload as the endpoint's message does.
func (s *Server) accepted(w http.ResponseWriter, kind resource.Type, record resource.Object, what string) bool {
	problem := recordChecker{kind, s.known}.check(record)
	if problem != nil {
		s.failure(w, problem.status, "Error while processing "+what+": "+problem.message)
	}
	return problem == nil
}

func (c recordChecker) object(s *schema.Node, object map[string]any, path string) *rejection {
	class := schema.NativeClass(c.kind.Kind(), s.Name)
	for _, key := range slices.Sorted(maps.Keys(object)) {
		value, field := object[key], path+"."+key
		skip, problem := normalized(class, key, value, field)
		if problem != nil {
			return problem
		}
		if skip {
			continue
		}
		property, found := s.Properties[key]
		if !found || resolve(property).ReadOnly {
			if c.known[class+"."+key] || slices.Contains(schema.NativeFieldDifferences(), schema.NativeFieldDifference{Class: class, Field: key, Native: true}) {
				continue
			}
			return reject(path, "unknown %s keys: '%s'", class, key)
		}
		if problem := c.value(property, value, field); problem != nil {
			return problem
		}
	}
	// Ref classes need a target (util.py:1481,1616).
	if strings.HasSuffix(class, "Ref") && falsy(object["ref"]) {
		return reject(path, "'%s' requires a non-empty 'ref'", class)
	}
	if class == "Date" {
		return dateLength(object, path)
	}
	return nil
}

// normalized reports a key that normalization drops, clears or converts
// before validation, or the server's error for it.
func normalized(class, key string, value any, field string) (bool, *rejection) {
	object, isObject := value.(map[string]any)
	switch {
	case key == "_class":
		// The class derived from the parent key replaces a nested _class.
		return true, nil
	case key == "complete":
		// A scalar complete is dropped at any level (util.py:1647,1784).
		if _, isList := value.([]any); isObject || isList {
			return false, reject(field, "complete is not a scalar")
		}
		return true, nil
	case class == "Date" && key == "year":
		// Computed and dropped (util.py:1541,1731).
		return true, nil
	case key == "date" && value == nil:
		// Replaced by an empty date.
		return true, nil
	case slices.Contains([]string{"rect", "mother_handle", "father_handle", "famc"}, key) && falsy(value):
		// Any falsy value becomes null, which the native schemas allow (util.py:1771).
		return true, nil
	case class == "Event" && key == "place" && value == nil:
		// The native schema allows a null place (gramps/gen/lib/event.py:188).
		return true, nil
	case isObject && (slices.Contains(typeKeys, key) || class == "StyledTextTag" && key == "name"):
		// A native type object passes; without _class it fails later with a
		// 500 (util.py:1614,1754,1762,1770).
		if _, named := object["_class"].(string); !named {
			return false, &rejection{http.StatusInternalServerError, field + ": type object without _class"}
		}
		return true, nil
	}
	return false, nil
}

func (c recordChecker) value(node *schema.Node, value any, path string) *rejection {
	s := resolve(node)
	if s.Type == "" {
		return nil
	}
	switch value := value.(type) {
	case map[string]any:
		if s.Type == "object" {
			return c.object(s, value, path)
		}
	case []any:
		if s.Type == "array" {
			for i, item := range value {
				if problem := c.value(s.Items, item, fmt.Sprintf("%s[%d]", path, i)); problem != nil {
					return problem
				}
			}
			return nil
		}
	case string:
		if s.Type == "string" {
			return nil
		}
	case bool:
		if s.Type == "boolean" {
			return nil
		}
	case json.Number:
		if s.Type == "number" {
			return nil
		}
		if s.Type == "integer" {
			return c.integer(value, path)
		}
	}
	return reject(path, "is not of type '%s'", s.Type)
}

// integer accepts integral floats, as jsonschema does, and checks the native
// gender and confidence bounds; any note format is accepted
// (gramps/gen/lib/note.py:114).
func (c recordChecker) integer(number json.Number, path string) *rejection {
	value, err := strconv.ParseFloat(number.String(), 64)
	if err != nil || value != math.Trunc(value) {
		return reject(path, "is not of type 'integer'")
	}
	maximum, limited := schema.IntegerLimit(c.kind.Kind(), strings.TrimPrefix(path, "$."))
	if limited && c.kind != resource.Notes && (value < 0 || value > float64(maximum)) {
		return reject(path, "must be between 0 and %d", maximum)
	}
	return nil
}

// dateLength is the server's only date tuple check: four dateval values, or
// eight for a range or span, with a missing dateval counting as four and no
// minimum for text-only or unknown modifiers (util.py:1492-1520).
func dateLength(date map[string]any, path string) *rejection {
	modifier := 0.0
	if number, ok := date["modifier"].(json.Number); ok {
		modifier, _ = strconv.ParseFloat(number.String(), 64)
	}
	minimum := map[float64]int{0: 4, 1: 4, 2: 4, 3: 4, 4: 8, 5: 8, 7: 4, 8: 4}[modifier]
	length := 4
	if values, present := date["dateval"].([]any); present {
		length = len(values) // The property check has rejected other types.
	}
	if length < minimum {
		return reject(path, "'Date' with modifier %v requires at least %d values in 'dateval'", modifier, minimum)
	}
	return nil
}

// falsy reports a JSON value Python treats as false.
func falsy(value any) bool {
	switch value := value.(type) {
	case nil:
		return true
	case bool:
		return !value
	case string:
		return value == ""
	case json.Number:
		number, err := strconv.ParseFloat(value.String(), 64)
		return err == nil && number == 0
	case []any:
		return len(value) == 0
	case map[string]any:
		return len(value) == 0
	}
	return false
}
