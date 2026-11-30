package resource

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/resource/schema"
)

// Generic reference edits accept these fields. Family memberships, parents and
// children are reciprocal and use the family workflows.
var (
	editableScalarReferences = map[string]Type{"source_handle": Sources, "place": Places, "famc": Families}
	editableHandleLists      = map[string]Type{"note_list": Notes, "citation_list": Citations, "tag_list": Tags}
	editableLinkLists        = map[string]Type{"event_ref_list": Events, "person_ref_list": People, "media_list": Media, "reporef_list": Repositories, "placeref_list": Places}
)

// Every native reference field, for backlink locations and merge redirection.
var (
	scalarReferenceFields = union(editableScalarReferences, map[string]Type{"father_handle": People, "mother_handle": People})
	handleListFields      = union(editableHandleLists, map[string]Type{"family_list": Families, "parent_family_list": Families})
	linkListFields        = union(editableLinkLists, map[string]Type{"child_ref_list": People})
)

// ReferenceField returns the record type a native scalar reference or
// handle list holds, from the last segment of a field path.
func ReferenceField(path string) (Type, bool) {
	key := path[strings.LastIndex(path, ".")+1:]
	if t, ok := scalarReferenceFields[key]; ok {
		return t, true
	}
	t, ok := handleListFields[key]
	return t, ok
}

func union(a, b map[string]Type) map[string]Type {
	out := maps.Clone(a)
	maps.Copy(out, b)
	return out
}

// RedirectReferences changes only native references and styled Gramps handle
// links. Plain text, attributes and unrelated extension fields remain untouched.
func RedirectReferences(record Object, target Type, oldHandle, newHandle string) {
	walkReferences(record, target, oldHandle, func(_ string, replace func(string)) { replace(newHandle) })
}

// ReferenceLocations inspects native reference fields, including nested lists.
// Unfamiliar metadata and server expansions are not treated as references.
func ReferenceLocations(record Object, target Type, handle string) []string {
	paths := []string{}
	walkReferences(record, target, handle, func(path string, _ func(string)) { paths = append(paths, path) })
	return paths
}

// WithoutListReferences returns a copy of record with handle removed from
// every native handle list of target, including nested ones, as the server
// removes a deleted note from its owners. Styled links remain.
func WithoutListReferences(record Object, target Type, handle string) (Object, error) {
	out, err := Clone(record)
	if err != nil {
		return nil, err
	}
	var walk func(any)
	walk = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			for key, item := range value {
				if key == "_class" || slices.Contains(schema.ResponseSections, key) {
					continue
				}
				if items, ok := item.([]any); ok && handleListFields[key] == target {
					value[key] = slices.DeleteFunc(items, func(item any) bool { return item == handle })
					continue
				}
				walk(item)
			}
		case []any:
			for _, item := range value {
				walk(item)
			}
		}
	}
	walk(map[string]any(out))
	return out, nil
}

// walkReferences visits each native reference to handle in sorted field order,
// with its path and a function replacing it with another handle.
func walkReferences(record Object, target Type, handle string, visit func(path string, replace func(string))) {
	link := func(handle string) string { return "gramps://" + Class(target) + "/handle/" + handle }
	var walk func(any, string, Type)
	walk = func(value any, path string, refType Type) {
		switch value := value.(type) {
		case map[string]any:
			if value["name"] == "link" && value["value"] == link(handle) {
				visit(path+".value", func(next string) { value["value"] = link(next) })
			}
			for _, key := range slices.Sorted(maps.Keys(value)) {
				if key == "_class" || slices.Contains(schema.ResponseSections, key) {
					continue
				}
				field := key
				if path != "" {
					field = path + "." + key
				}
				collection := scalarReferenceFields[key]
				if key == "ref" {
					collection = refType
				}
				if collection == target && value[key] == handle {
					visit(field, func(next string) { value[key] = next })
				}
				if handleListFields[key] == target {
					items, _ := value[key].([]any)
					for i, item := range items {
						if item == handle {
							visit(fmt.Sprintf("%s[%d]", field, i), func(next string) { items[i] = next })
						}
					}
				}
				walk(value[key], field, linkListFields[key])
			}
		case []any:
			for i, item := range value {
				walk(item, fmt.Sprintf("%s[%d]", path, i), refType)
			}
		}
	}
	walk(map[string]any(record), "", Type{})
}
