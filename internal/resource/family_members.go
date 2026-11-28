package resource

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
)

// FamiliesForPeople discovers family-side parent and child memberships, including
// asymmetric links absent from Person.family_list or parent_family_list. Queries
// supply handles only; fresh full native reads establish the actual memberships.
func FamiliesForPeople(ctx context.Context, client *gramps.Client, handles []string) ([]Object, error) {
	requested, err := requestedHandles(handles)
	if err != nil {
		return nil, err
	}
	chunks := slices.Collect(slices.Chunk(requested, 64))
	origins := map[string][]int{}
	for index, chunk := range chunks {
		values := StringArray(chunk)
		query := StructuredQuery{Select: []any{"handle"}, Where: []Object{{"or": []any{
			map[string]any{"column": "father_handle", "op": "in", "value": values},
			map[string]any{"column": "mother_handle", "op": "in", "value": values},
			map[string]any{"exists": map[string]any{"relationship": "children", "where": []any{
				map[string]any{"column": "handle", "op": "in", "value": values},
			}}},
		}}}, Limit: 1000, Count: false}
		result, err := QueryRecords(ctx, client, Families, query, true, 0)
		if err != nil {
			return nil, err
		}
		if !result.Complete {
			return nil, fmt.Errorf("incomplete family membership query")
		}
		for _, row := range result.Items {
			handle, ok := row["handle"].(string)
			if !ok {
				return nil, fmt.Errorf("family membership query returned a malformed identity")
			}
			if _, err := requestedHandles([]string{handle}); err != nil {
				return nil, err
			}
			origins[handle] = append(origins[handle], index)
		}
	}
	familyHandles := slices.Sorted(maps.Keys(origins))
	stored, err := StoredBatch(ctx, client, Families, familyHandles, nil, nil)
	if err != nil {
		return nil, err
	}
	records := make([]Object, 0, len(familyHandles))
	for _, handle := range familyHandles {
		family := stored[handle]
		if family == nil {
			return nil, fault.StaleReview(fmt.Errorf("family %s disappeared; repeat discovery", handle))
		}
		children, _, err := family.ObjectsField("child_ref_list")
		if err != nil {
			return nil, err
		}
		parents, err := nativeFamilyParents(family)
		if err != nil {
			return nil, err
		}
		members := map[string]bool{parents.Father: true, parents.Mother: true}
		for _, child := range children {
			members[child.Str("ref")] = true
		}
		for _, index := range origins[handle] {
			if !slices.ContainsFunc(chunks[index], func(person string) bool { return members[person] }) {
				return nil, fault.StaleReview(fmt.Errorf("family %s memberships changed or were unrequested; repeat discovery", handle))
			}
		}
		records = append(records, family)
	}
	return records, nil
}

type familyParents struct{ Father, Mother string }

func nativeFamilyParents(record Object) (familyParents, error) {
	for _, field := range []string{"father_handle", "mother_handle"} {
		value := record[field]
		if value != nil {
			if _, ok := value.(string); !ok {
				return familyParents{}, fmt.Errorf("family %s must be a native handle or null", field)
			}
		}
	}
	return familyParents{record.Str("father_handle"), record.Str("mother_handle")}, nil
}
