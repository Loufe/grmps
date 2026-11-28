package schema

import (
	"fmt"
	"maps"
	"slices"
)

// NativeFieldDifference is a field where native Gramps serialization differs
// from the pinned API's advertised component schema. Native fields are present
// natively but not advertised; the others are advertised but absent natively.
// Writable native fields are handle lists accepted in mutation input; the
// others are stored native state left to the server.
type NativeFieldDifference struct {
	Class    string `json:"class"`
	Field    string `json:"field"`
	Native   bool   `json:"native"`
	Writable bool   `json:"writable"`
}

// nativeFieldDifferences records Gramps 6.0.8 classes against API 3.23.1.
// Validation and discovery apply them to the pinned document, which stays
// intact; the native contract suite fails when this list is stale or
// incomplete for the fields it reads back.
var nativeFieldDifferences = []NativeFieldDifference{
	// EventReference omits the citation base serialized for person and
	// family event references.
	{Class: "EventRef", Field: "citation_list", Native: true, Writable: true},
	// Source and citation attributes are advertised as Attribute, but native
	// SrcAttribute has no citation or note lists.
	{Class: "SrcAttribute", Field: "citation_list"},
	{Class: "SrcAttribute", Field: "note_list"},
	// Stored native state that the advertised schemas omit. Date.year, by
	// contrast, is advertised and emitted but computed from dateval.
	{Class: "Date", Field: "format", Native: true},
	{Class: "Family", Field: "complete", Native: true},
}

// NativeFieldDifferences returns an owned copy of the recorded differences.
func NativeFieldDifferences() []NativeFieldDifference {
	return slices.Clone(nativeFieldDifferences)
}

func nativeOnlyField(class, field string) bool {
	return slices.Contains(nativeFieldDifferences, NativeFieldDifference{Class: class, Field: field, Native: true})
}

// applyNativeFields adjusts a resolved schema's own property map to the
// native class's input fields.
func applyNativeFields(s *Node, class string) {
	for _, difference := range nativeFieldDifferences {
		switch {
		case difference.Class != class:
		case !difference.Native:
			delete(s.Properties, difference.Field)
		case difference.Writable:
			s.Properties[difference.Field] = &Node{Type: "array", Items: &Node{Type: "string"}}
		}
	}
}

// ResponseSections are computed by the server and added to a read only on
// request. They are never native fields or stored with a record.
var ResponseSections = []string{"profile", "extended", "backlinks"}

// ServerManaged are the root fields the server assigns or computes: the record
// identity, its change time and the response sections. Planned changes and
// generic mutations never treat them as record content; checks that ignore
// further fields name those extras beside this set.
var ServerManaged = slices.Clip(slices.Concat([]string{"handle", "gramps_id", "change"}, ResponseSections))

// CheckNativeFields compares a record read from a native server with the
// schema used for validation and the stored native-only fields. It reports
// unknown native fields, schema fields absent from native objects and
// object/array shape conflicts. observed collects each compared native class
// and CLASS.FIELD read.
func CheckNativeFields(kind Kind, record map[string]any, observed map[string]bool) ([]string, error) {
	root, err := Record(kind)
	if err != nil {
		return nil, err
	}
	var problems []string
	var walk func(*Node, any, string) error
	walk = func(raw *Node, value any, path string) error {
		s, err := Resolve(raw)
		if err != nil {
			return err
		}
		switch value := value.(type) {
		case map[string]any:
			if s.Type != "object" {
				if s.Type != "" {
					problems = append(problems, fmt.Sprintf("%s: native object, schema %s", path, s.Type))
				}
				return nil
			}
			label := path
			if s.Name != "" {
				label = NativeClass(kind, s.Name)
				observed[label] = true
			}
			for _, key := range slices.Sorted(maps.Keys(value)) {
				property, exists := s.Properties[key]
				observed[label+"."+key] = true
				if key == "_class" || !exists && nativeOnlyField(label, key) {
					continue
				}
				if !exists {
					problems = append(problems, fmt.Sprintf("%s.%s: native field missing from the schema (at %s)", label, key, path))
					continue
				}
				if err := walk(property, value[key], path+"."+key); err != nil {
					return err
				}
			}
			for _, key := range slices.Sorted(maps.Keys(s.Properties)) {
				if _, exists := value[key]; !exists && key != "_class" && !s.Properties[key].ReadOnly && !slices.Contains(ResponseSections, key) {
					problems = append(problems, fmt.Sprintf("%s.%s: schema field absent natively (at %s)", label, key, path))
				}
			}
		case []any:
			if s.Type != "array" {
				if s.Type != "" {
					problems = append(problems, fmt.Sprintf("%s: native array, schema %s", path, s.Type))
				}
				return nil
			}
			for i, item := range value {
				if err := walk(s.Items, item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err = walk(root, record, kind.Name)
	return problems, err
}
