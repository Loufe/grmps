package resource

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
)

// FamilyMembership is a read-only matching hint, never a native write snapshot.
type FamilyMembership struct {
	Handle, Father, Mother string
	Children               []string
}

func (family FamilyMembership) Members() []string {
	return append([]string{family.Father, family.Mother}, family.Children...)
}

// FamilyMembershipsForPeople uses the size of the already complete person
// catalog to choose discovery. Small selections retain bounded queries; a
// multi-batch selection covering a quarter of the people reads projected families once.
// Privacy and asymmetric links are determined by the native family-side data.
func FamilyMembershipsForPeople(ctx context.Context, client *gramps.Client, handles []string, population int) ([]FamilyMembership, error) {
	requested, err := requestedHandles(handles)
	if err != nil || len(requested) == 0 {
		return nil, err
	}
	if population < len(requested) {
		return nil, fmt.Errorf("family matching requires a complete person catalog covering every candidate")
	}
	var records []Object
	if len(requested) <= 64 || len(requested) <= (population-1)/4 {
		records, err = FamiliesForPeople(ctx, client, requested)
	} else {
		var catalog Collection
		catalog, err = ReadCollection(ctx, client, "families/", url.Values{
			"pagesize": {"1000"}, "keys": {"handle,father_handle,mother_handle,child_ref_list"},
		})
		records = catalog.Records
	}
	if err != nil {
		return nil, err
	}
	selected := make(map[string]bool, len(requested))
	for _, handle := range requested {
		selected[handle] = true
	}
	result := []FamilyMembership{}
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		handle, ok := record["handle"].(string)
		if !ok {
			return nil, fmt.Errorf("family membership returned a malformed identity")
		}
		if _, err := requestedHandles([]string{handle}); err != nil {
			return nil, err
		}
		parents, err := nativeFamilyParents(record)
		if err != nil {
			return nil, err
		}
		children, _, err := record.ObjectsField("child_ref_list")
		if err != nil {
			return nil, err
		}
		membership := FamilyMembership{Handle: handle, Father: parents.Father, Mother: parents.Mother, Children: []string{}}
		for _, child := range children {
			ref, ok := child["ref"].(string)
			if !ok || ref == "" {
				return nil, fmt.Errorf("family %s has a malformed child reference", handle)
			}
			membership.Children = append(membership.Children, ref)
		}
		if slices.ContainsFunc(membership.Members(), func(person string) bool { return selected[person] }) {
			result = append(result, membership)
		}
	}
	slices.SortFunc(result, func(a, b FamilyMembership) int { return strings.Compare(a.Handle, b.Handle) })
	return result, nil
}
