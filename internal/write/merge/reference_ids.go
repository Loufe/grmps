package merge

import (
	"context"
	"maps"
	"net/url"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

// referenceIDs reads the Gramps IDs of the records that differing native
// references name, keyed by handle. Missing records and tags, which have no
// Gramps ID, are left out.
func referenceIDs(ctx context.Context, client *gramps.Client, differences []resource.Object) (map[string]string, error) {
	byType := map[resource.Type][]string{}
	for _, change := range differences {
		t, ok := resource.ReferenceField(change.Str("field"))
		if !ok || t == resource.Tags {
			continue
		}
		for _, side := range []string{"from", "to"} {
			for _, handle := range referenceHandles(change[side]) {
				if !slices.Contains(byType[t], handle) {
					byType[t] = append(byType[t], handle)
				}
			}
		}
	}
	ids := map[string]string{}
	for _, t := range slices.SortedFunc(maps.Keys(byType), resource.Type.Compare) {
		records, err := resource.StoredBatch(ctx, client, t, byType[t], byType[t], url.Values{"keys": {"handle,gramps_id"}})
		if err != nil {
			return nil, err
		}
		for handle, record := range records {
			if id := record.Str("gramps_id"); id != "" {
				ids[handle] = id
			}
		}
	}
	return ids, nil
}

// withReferenceIDs adds from_id and to_id, or from_ids and to_ids for handle
// lists, beside differing native references.
func withReferenceIDs(differences []resource.Object, ids map[string]string) []resource.Object {
	for _, change := range differences {
		if _, ok := resource.ReferenceField(change.Str("field")); !ok {
			continue
		}
		for _, side := range []string{"from", "to"} {
			switch value := change[side].(type) {
			case string:
				if id, ok := ids[value]; ok {
					change[side+"_id"] = id
				}
			case []any:
				// Unknown IDs stay null, so the list aligns with the handles.
				aligned, known := make([]any, len(value)), false
				for i, handle := range value {
					text, _ := handle.(string)
					if id, ok := ids[text]; ok {
						aligned[i], known = id, true
					}
				}
				if known {
					change[side+"_ids"] = aligned
				}
			}
		}
	}
	return differences
}

func referenceHandles(value any) []string {
	switch value := value.(type) {
	case string:
		if value == "" {
			return nil
		}
		return []string{value}
	case []any:
		handles := []string{}
		for _, item := range value {
			if handle, ok := item.(string); ok && handle != "" {
				handles = append(handles, handle)
			}
		}
		return handles
	}
	return nil
}
