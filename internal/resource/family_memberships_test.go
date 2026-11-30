package resource_test

import (
	"fmt"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestFamilyMatchingAdaptsToCandidateCoverage(t *testing.T) {
	fake := grampsfake.New(t)
	people := []string{}
	for i := range 1001 {
		handle := fmt.Sprintf("person-%04d", i)
		people = append(people, handle)
		fake.Seed(t, "families", resource.Object{"handle": fmt.Sprintf("family-%04d", i), "child_ref_list": []any{resource.Object{"ref": handle, "future": true}}})
	}
	for _, test := range []struct{ candidates, requests int }{{1, 2}, {64, 2}, {65, 4}, {250, 8}, {251, 2}, {500, 2}, {501, 2}, {1001, 2}} {
		before := len(fake.Requests())
		memberships, err := resource.FamilyMembershipsForPeople(t.Context(), fake.Client(), people[:test.candidates], len(people))
		requests := fake.Requests()[before:]
		if err != nil || len(memberships) != test.candidates || len(requests) != test.requests {
			t.Fatal("wrong strategy or matching coverage", test, len(memberships), len(requests), err)
		}
		for i, membership := range memberships {
			if membership.Handle != fmt.Sprintf("family-%04d", i) || len(membership.Children) != 1 || membership.Children[0] != people[i] {
				t.Fatal("membership hints changed", membership)
			}
		}
		if test.candidates >= 251 {
			for _, request := range requests {
				if request.Method != "GET" || request.Query.Get("keys") == "" || request.Query.Has("handles") {
					t.Fatal("broad matching repeated queries or read full snapshots", request)
				}
			}
		}
	}
}

func TestFamilyMatchingValidatesCatalogCoverageBeforeReading(t *testing.T) {
	fake := grampsfake.New(t)
	if _, err := resource.FamilyMembershipsForPeople(t.Context(), fake.Client(), []string{"person"}, 0); err == nil || len(fake.Requests()) != 0 {
		t.Fatal("incomplete person catalog used for strategy selection", err)
	}
	if values, err := resource.FamilyMembershipsForPeople(t.Context(), fake.Client(), nil, 0); err != nil || len(values) != 0 || len(fake.Requests()) != 0 {
		t.Fatal("empty match read families", values, err)
	}
}
