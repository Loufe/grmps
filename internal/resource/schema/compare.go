package schema

import (
	"errors"
	"maps"
	"slices"

	"github.com/Loufe/grmps/internal/jsoninput"
)

// Comparison is a live OpenAPI document compared with the pinned one: the
// live advertised version, both documents' sorted "METHOD PATH" operations,
// and component schemas missing, added or with changed own field names.
type Comparison struct {
	Version                      string
	Live, Pinned                 []string
	MissingSchemas, AddedSchemas []string
	Changed                      []SchemaChange
}

// SchemaChange is a component schema whose own field names differ between the pinned and live documents.
type SchemaChange struct {
	Schema        string   `json:"schema"`
	MissingFields []string `json:"missing_fields"`
	AddedFields   []string `json:"added_fields"`
}

// Compare compares a live OpenAPI document with the pinned contract.
func Compare(document []byte) (Comparison, error) {
	var live specification
	if jsoninput.Decode(document, &live) != nil || live.Paths == nil {
		return Comparison{}, errors.New("server returned an invalid OpenAPI document")
	}
	pinned := pinnedSpec()
	result := Comparison{Version: live.Info.Version, Live: live.operations(), Pinned: pinned.operations(), MissingSchemas: []string{}, AddedSchemas: []string{}, Changed: []SchemaChange{}}
	for _, name := range slices.Sorted(maps.Keys(pinned.Components.Schemas)) {
		other, exists := live.Components.Schemas[name]
		if other == nil {
			other = &Node{}
		}
		if !exists {
			result.MissingSchemas = append(result.MissingSchemas, name)
			continue
		}
		removed, extra := fieldChanges(pinned.Components.Schemas[name], other)
		if len(removed)+len(extra) > 0 {
			result.Changed = append(result.Changed, SchemaChange{Schema: name, MissingFields: removed, AddedFields: extra})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(live.Components.Schemas)) {
		if _, exists := pinned.Components.Schemas[name]; !exists {
			result.AddedSchemas = append(result.AddedSchemas, name)
		}
	}
	return result, nil
}

// fieldChanges compares a component's own advertised property names.
func fieldChanges(pinned, live *Node) (missing, added []string) {
	missing, added = []string{}, []string{}
	for _, key := range slices.Sorted(maps.Keys(pinned.Properties)) {
		if _, exists := live.Properties[key]; !exists {
			missing = append(missing, key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(live.Properties)) {
		if _, exists := pinned.Properties[key]; !exists {
			added = append(added, key)
		}
	}
	return missing, added
}
