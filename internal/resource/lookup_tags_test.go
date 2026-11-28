package resource_test

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestNamedTagsResolveAcrossReadPaths(t *testing.T) {
	for _, name := range []string{"Reviewed", "Research/Review, 2026", "..", "  Exact  "} {
		t.Run(name, func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.Seed(t, "tags", resource.Object{"handle": "tag1", "name": name})
			if different := strings.TrimSpace(strings.ToLower(name)); different != name {
				fake.Seed(t, "tags", resource.Object{"handle": "different", "name": different})
			}
			kind := resource.Tags
			lookup := resource.NewPlanningLookup(fake.Client())
			refs := []string{"name:" + name, "handle:tag1", "name:" + name}
			if err := lookup.Resolve(t.Context(), kind, refs); err != nil {
				t.Fatal(err)
			}
			handles, err := lookup.Handles(t.Context(), kind, refs)
			if err != nil || !slices.Equal(handles, []string{"tag1"}) {
				t.Fatal("mixed name and handle references did not share their owner", handles, err)
			}
			tag, err := lookup.Find(t.Context(), kind, refs[0])
			if err != nil || tag.Str("name") != name {
				t.Fatal("exact name changed", tag, err)
			}
			tag["name"] = "Caller mutation"
			if tag, err = lookup.Find(t.Context(), kind, refs[0]); err != nil || tag.Str("name") != name {
				t.Fatal("caller modified the name index", tag, err)
			}
			originals, err := lookup.Originals()
			if err != nil || len(originals) != 1 || originals[0].Record.Str("name") != name {
				t.Fatal("name and handle reads did not retain one full original", originals, err)
			}
			for _, query := range []url.Values{nil, {"keys": {"handle,name"}}} {
				body, err := resource.Get(t.Context(), fake.Client(), kind, refs[0], query)
				var record resource.Object
				if err != nil || jsoninput.Decode(body, &record) != nil || record.Str("handle") != "tag1" || record.Str("name") != name {
					t.Fatal("direct named read failed", string(body), err)
				}
			}
			for _, request := range fake.Requests() {
				if strings.Contains(request.Query.Get("handles"), "name:") {
					t.Fatal("tag name was sent as a native handle", request)
				}
			}
		})
	}
}

func TestNamedTagReferencesRejectEmptyNamesBeforeReading(t *testing.T) {
	fake := grampsfake.New(t)
	for _, ref := range []string{"name:", "name: \t"} {
		err := resource.NewLookup(fake.Client()).Resolve(t.Context(), resource.Tags, []string{ref})
		var domain *fault.Error
		if !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode || len(fake.Requests()) != 0 {
			t.Fatal("empty tag name did not stop at the reference boundary", err, fake.Requests())
		}
	}
}

func TestNamedTagResolutionRejectsMissingAndAmbiguousNames(t *testing.T) {
	for _, ambiguous := range []bool{false, true} {
		t.Run(fmt.Sprint("ambiguous=", ambiguous), func(t *testing.T) {
			fake := grampsfake.New(t)
			if ambiguous {
				fake.Seed(t, "tags", resource.Object{"handle": "tag1", "name": "Reviewed"}, resource.Object{"handle": "tag2", "name": "Reviewed"})
			}
			kind := resource.Tags
			for _, read := range []func() error{
				func() error {
					_, err := resource.NewLookup(fake.Client()).Find(t.Context(), kind, "name:Reviewed")
					return err
				},
				func() error {
					return resource.NewLookup(fake.Client()).Resolve(t.Context(), kind, []string{"name:Reviewed"})
				},
				func() error {
					_, err := resource.Get(t.Context(), fake.Client(), kind, "name:Reviewed", nil)
					return err
				},
			} {
				err := read()
				if err == nil {
					t.Fatal("missing or ambiguous tag was accepted")
				}
				var domain *fault.Error
				if ambiguous && (!errors.As(err, &domain) || domain.Code != fault.AmbiguousCode) {
					t.Fatal("ambiguous tag lost its domain category", err)
				}
				if !ambiguous && !strings.Contains(err.Error(), `no tag named "Reviewed"`) {
					t.Fatal("missing name was interpreted as a handle", err)
				}
			}
		})
	}
}

func TestNamedTagResolutionFollowsPlannedRenames(t *testing.T) {
	for _, indexFirst := range []bool{false, true} {
		t.Run(fmt.Sprint("index first=", indexFirst), func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.Seed(t, "tags", resource.Object{"handle": "tag1", "name": "Original"})
			kind := resource.Tags
			lookup := resource.NewPlanningLookup(fake.Client())
			if indexFirst {
				if err := lookup.Resolve(t.Context(), kind, []string{"name:Original"}); err != nil {
					t.Fatal(err)
				}
			}
			renamed, err := lookup.Find(t.Context(), kind, "handle:tag1")
			if err != nil {
				t.Fatal(err)
			}
			renamed["name"] = "Renamed/Exact"
			for _, record := range []resource.Object{renamed, {"handle": "planned", "name": "New"}} {
				if err := lookup.Remember(kind, record); err != nil {
					t.Fatal(err)
				}
			}
			if err := lookup.Resolve(t.Context(), kind, []string{"name:Renamed/Exact", "name:New", "handle:tag1"}); err != nil {
				t.Fatal("planned names did not resolve", err)
			}
			for ref, handle := range map[string]string{"name:Renamed/Exact": "tag1", "name:New": "planned"} {
				if tag, err := lookup.Find(t.Context(), kind, ref); err != nil || tag.Str("handle") != handle {
					t.Fatal("planned name resolved the wrong owner", ref, tag, err)
				}
			}
			if _, err := lookup.Find(t.Context(), kind, "name:Original"); err == nil {
				t.Fatal("old name retained a cached alias after rename")
			}
			originals, err := lookup.Originals()
			if err != nil || len(originals) != 1 || originals[0].Record.Str("name") != "Original" {
				t.Fatal("planned tags changed original snapshots", originals, err)
			}
			if err := lookup.Remember(kind, resource.Object{"handle": "planned", "name": "Renamed/Exact"}); err != nil {
				t.Fatal(err)
			}
			var domain *fault.Error
			if err := lookup.Resolve(t.Context(), kind, []string{"name:Renamed/Exact"}); !errors.As(err, &domain) || domain.Code != fault.AmbiguousCode {
				t.Fatal("planned duplicate name reused a cached owner", err)
			}
		})
	}
}
