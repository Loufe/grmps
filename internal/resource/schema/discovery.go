package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/nativecode"
)

func serverManaged(kind Kind) string { return "server-managed; use " + kind.Name + " get" }

// Workflow is shared by validation and discovery. A nonempty result
// means the field is protected from generic mutations.
func Workflow(kind Kind, path string) string {
	if slices.Contains(ServerManaged, path) {
		return serverManaged(kind)
	}
	switch kind.Name {
	case "people":
		switch path {
		case "family_list":
			return "families set-parent"
		case "parent_family_list":
			return "families add-child/remove-child/replace-child"
		case "birth_ref_index", "death_ref_index":
			return "people attach-event --primary birth|death; people clear-primary"
		}
	case "families":
		if path == "father_handle" || path == "mother_handle" {
			return "families set-parent"
		}
		if path == "child_ref_list" {
			return "families add-child/remove-child/replace-child"
		}
	case "media":
		if path == "path" || path == "checksum" {
			return "media upload FILE; media verify ID (original-file identity)"
		}
	}
	return ""
}

// WritableFields describes a record type's fields below path, to depth, in the pinned API version.
type WritableFields struct {
	Type       string        `json:"type"`
	APIVersion string        `json:"api_version"`
	Path       string        `json:"path"`
	Depth      int           `json:"depth"`
	Fields     []FieldSchema `json:"fields"`
}

// FieldSchema describes one field: its path and JSON type, whether input sets it or which workflow does, an example, and its allowed values, bounds and readable forms.
type FieldSchema struct {
	Path                 string  `json:"path"`
	Type                 string  `json:"type"`
	ItemsType            string  `json:"items_type,omitempty"`
	ItemsClass           string  `json:"items_class,omitempty"`
	Writable             bool    `json:"writable"`
	Workflow             string  `json:"workflow,omitempty"`
	EditWith             string  `json:"edit_with,omitempty"`
	Nullable             bool    `json:"nullable"`
	RequiredInFullObject bool    `json:"required_in_full_object"`
	InputOnly            bool    `json:"input_only,omitempty"`
	Constant             *string `json:"constant,omitempty"`
	*FieldExample
	Enum             []any                  `json:"enum,omitempty"`
	Minimum          json.Number            `json:"minimum,omitempty"`
	Maximum          json.Number            `json:"maximum,omitempty"`
	ReadableExamples []string               `json:"readable_examples,omitempty"`
	Calendars        []string               `json:"calendars,omitempty"`
	NewYears         []string               `json:"new_years,omitempty"`
	ReadableValues   map[string]json.Number `json:"readable_values,omitempty"`
}

// FieldExample is a value input may give a field, null for a field of any type. A field a workflow sets has none.
type FieldExample struct {
	Example any `json:"example"`
}

// Writable describes the same resolved schemas used for mutation input.
// The [] marker denotes an array item for discovery, never a positional index.
func Writable(kind Kind, path string, depth int) (WritableFields, error) {
	if depth < 1 || depth > 8 {
		return WritableFields{}, fault.InvalidInput(errors.New("depth must be between 1 and 8"))
	}
	root, err := Record(kind)
	if err != nil {
		return WritableFields{}, err
	}
	start, workflow, required, parentClass, err := locateSchemaPath(kind, root, path)
	if err != nil {
		return WritableFields{}, err
	}
	w := schemaWalker{kind: kind, fields: []FieldSchema{}}
	if err := w.walk(start, path, depth, workflow, required, parentClass); err != nil {
		return WritableFields{}, err
	}
	return WritableFields{Type: kind.Singular, APIVersion: OpenAPIVersion, Path: path, Depth: depth, Fields: w.fields}, nil
}

// locateSchemaPath resolves a discovery path from the record schema, carrying
// the workflow restriction, requiredness and native class inherited there.
func locateSchemaPath(kind Kind, root *Node, path string) (s *Node, workflow string, required bool, parentClass string, err error) {
	s, parentClass = root, root.Name
	if path == "" {
		return s, "", false, parentClass, nil
	}
	current := ""
	for _, part := range strings.Split(path, ".") {
		key := strings.TrimSuffix(part, "[]")
		if s, err = Resolve(s); err != nil {
			return nil, "", false, "", err
		}
		properties := discoveryProperties(kind, s)
		if s.Type != "object" || key == "" || properties[key] == nil {
			return nil, "", false, "", fault.InvalidInput(fmt.Errorf("unknown schema path %q; use object fields and [] for array items", path))
		}
		parentClass = s.Name
		required = slices.Contains(s.Required, key)
		if current != "" {
			current += "."
		}
		current += key
		if restriction := Workflow(kind, current); restriction != "" {
			workflow = restriction
		}
		if s, err = Resolve(properties[key]); err != nil {
			return nil, "", false, "", err
		}
		if s.ReadOnly && workflow == "" {
			workflow = serverManaged(kind)
		}
		if strings.HasSuffix(part, "[]") {
			if s.Type != "array" {
				return nil, "", false, "", fmt.Errorf("%s is not an array", current)
			}
			if s, err = Resolve(s.Items); err != nil {
				return nil, "", false, "", err
			}
			current += "[]"
		}
	}
	return s, workflow, required, parentClass, nil
}

type schemaWalker struct {
	kind   Kind
	fields []FieldSchema
}

// walk describes the field at path and, within the remaining depth, its
// object properties or array item properties.
func (w *schemaWalker) walk(raw *Node, path string, left int, workflow string, required bool, parentClass string) error {
	s, err := Resolve(raw)
	if err != nil {
		return err
	}
	if restriction := Workflow(w.kind, path); restriction != "" {
		workflow = restriction
	}
	if s.ReadOnly && workflow == "" {
		workflow = serverManaged(w.kind)
	}
	if path != "" {
		field, err := describeField(w.kind, s, path, workflow, required, parentClass)
		if err != nil {
			return err
		}
		w.fields = append(w.fields, field)
	}
	if left <= 1 && path != "" {
		return nil
	}
	childDepth := left
	if path != "" {
		childDepth--
	}
	prefix := path
	object := s
	if s.Type == "array" {
		object, err = Resolve(s.Items)
		if err != nil {
			return err
		}
		prefix += "[]"
	}
	if object.Type == "object" {
		properties := discoveryProperties(w.kind, object)
		for _, key := range slices.Sorted(maps.Keys(properties)) {
			child := key
			if prefix != "" {
				child = prefix + "." + key
			}
			if err := w.walk(properties[key], child, childDepth, workflow, slices.Contains(object.Required, key), object.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func describeField(kind Kind, s *Node, path, workflow string, required bool, parentClass string) (FieldSchema, error) {
	field := FieldSchema{Path: path, Type: schemaTypeName(s.Type), Writable: workflow == "", Workflow: workflow, Nullable: s.Nullable, RequiredInFullObject: required}
	if workflow == "" {
		field.FieldExample = &FieldExample{schemaExample(kind, path, s)}
	}
	if len(s.Enum) > 0 {
		field.Enum = slices.Clone(s.Enum)
	}
	if strings.HasSuffix(path, "._class") || path == "_class" {
		class := NativeClass(kind, parentClass)
		field.InputOnly, field.Constant, field.FieldExample = true, &class, &FieldExample{class}
	}
	if maximum, limited := IntegerLimit(kind, path); limited {
		field.Minimum, field.Maximum = json.Number("0"), json.Number(fmt.Sprint(maximum))
	}
	if s.Name == "Date" {
		field.ReadableExamples = []string{"1880", "about 1880-02", "between 1880 and 1882", "1900-02-29 (Julian)", "1731/32-02-11", "1735-04-10 (Julian, Mar25)", "1700-00-11", "5784-07-01 (Hebrew)", "text:Uncertain"}
		field.Calendars, field.NewYears = dates.Calendars(), dates.NewYears()
	}
	for _, name := range slices.Concat(nativecode.GenderNames, nativecode.ConfidenceNames) {
		if number, ok := ReadableInteger(kind, path, name); ok {
			if field.ReadableValues == nil {
				field.ReadableValues = map[string]json.Number{}
			}
			field.ReadableValues[name] = number
		}
	}
	if s.Type == "array" {
		item, err := Resolve(s.Items)
		if err != nil {
			return FieldSchema{}, err
		}
		field.ItemsType = schemaTypeName(item.Type)
		if item.Name != "" {
			field.ItemsClass = NativeClass(kind, item.Name)
		}
	}
	if index := strings.Index(path, "[]"); index >= 0 && workflow == "" {
		field.EditWith = kind.Name + " edit-item --list " + path[:index]
	}
	return field, nil
}

func schemaExample(kind Kind, path string, s *Node) any {
	if len(s.Enum) > 0 {
		return s.Enum[0]
	}
	if s.Name == "Date" {
		return "about 1880"
	}
	switch s.Type {
	case "object":
		return map[string]any{}
	case "array":
		return []any{}
	case "integer", "number":
		return json.Number("0")
	case "boolean":
		return false
	case "string":
		if path == "source_handle" {
			return "S0001"
		}
		if path == "place" {
			return "P0001"
		}
		if path == "type" {
			switch kind.Name {
			case "events":
				return "Census"
			case "notes":
				return "Research"
			case "repositories":
				return "Archive"
			case "families":
				return "Married"
			}
		}
		if strings.HasSuffix(path, "first_name") {
			return "Maria"
		}
		if strings.HasSuffix(path, "surname") {
			return "Sample"
		}
		if path == "color" {
			return "#008000"
		}
		if path == "title" {
			return "Parish register"
		}
		return "Example"
	}
	return nil
}

// NativeClass is the native class of a named component within a kind.
func NativeClass(kind Kind, name string) string {
	class := mapClass(name)
	if class == "Attribute" && (kind.Name == "sources" || kind.Name == "citations") {
		return "SrcAttribute"
	}
	return class
}
func schemaTypeName(typ string) string {
	if typ == "" {
		return "any"
	}
	return typ
}
func discoveryProperties(kind Kind, s *Node) map[string]*Node {
	properties := maps.Clone(s.Properties)
	// Validation accepts an implicit class marker on named native objects, even
	// where the embedded schema omits that optional property.
	if s.Type == "object" && s.Name != "" && properties["_class"] == nil {
		if properties == nil {
			properties = map[string]*Node{}
		}
		properties["_class"] = &Node{Type: "string", Enum: []any{NativeClass(kind, s.Name)}}
	}
	return properties
}
