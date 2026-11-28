package contract_test

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestNativeFamilyMembershipContract(t *testing.T) {
	requireContract(t)
	s := startServerRole(t, 5)
	father := s.written(t, "", "people", "create", "--given", "Father")
	mother := s.written(t, "", "people", "create", "--given", "Mother")
	child := s.written(t, "", "people", "create", "--given", "Child")
	regular := s.written(t, "", "families", "create", "--father", father.Str("handle"), "--mother", mother.Str("handle"), "--child", child.Str("handle"))
	s.command(t, "", "families", "create", "--mother", mother.Str("handle"))
	s.command(t, "", "families", "create", "--child", child.Str("handle"))
	s.command(t, "", "families", "create", "--father", father.Str("handle"), "--child", child.Str("handle"), "--input", `{"private":true}`)
	raw, err := endpoint.NativeRawRecord(t.Context(), s.client, resource.Families, s.stored(t, resource.Families, regular.Str("handle")))
	if err != nil {
		t.Fatal(err)
	}
	// Raw transactions preserve deliberately asymmetric family-side links.
	// One private child reference also exercises the guest's sanitized scope.
	for i := range 2 {
		family, _ := resource.Clone(raw)
		family["handle"], family["gramps_id"] = fmt.Sprintf("%032x", i+1), fmt.Sprintf("Fasymmetric%d", i)
		if i == 1 {
			resource.List(family["child_ref_list"])[0]["private"] = true
		}
		body, _ := resource.Encode([]resource.Object{{"type": "add", "_class": "Family", "handle": family.Str("handle"), "old": nil, "new": family}})
		if _, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "transactions/", Body: body}); err != nil {
			t.Fatal(err)
		}
		for _, record := range []resource.Object{s.stored(t, resource.People, father.Str("handle")), s.stored(t, resource.People, child.Str("handle"))} {
			if slices.Contains(resource.HandleValues(record, "family_list"), family.Str("handle")) || slices.Contains(resource.HandleValues(record, "parent_family_list"), family.Str("handle")) {
				t.Fatal("fixture did not preserve an asymmetric membership", record)
			}
		}
	}
	s.confirmed(t, "synthetic-members-guest-password\n", "users", "create", "SyntheticMembersGuest", "--email", "members@example.invalid", "--full-name", "Synthetic Members Guest", "--role", "guest", "--password", "@-")
	select {
	case <-time.After(time.Second):
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	guest := login(t, s.base[1], 30*time.Second, "SyntheticMembersGuest", "synthetic-members-guest-password")
	for _, client := range []*gramps.Client{s.client, guest} {
		for _, handles := range [][]string{
			{father.Str("handle")}, {mother.Str("handle")}, {child.Str("handle")},
			{father.Str("handle"), mother.Str("handle"), child.Str("handle"), child.Str("handle")},
			{"unrelated"},
		} {
			baseline, err := nativeFamilyMembersBaseline(t.Context(), client, handles)
			if err != nil {
				t.Fatal(err)
			}
			familyHandles := []string{}
			for _, family := range baseline {
				familyHandles = append(familyHandles, family.Str("handle"))
			}
			stored, err := resource.StoredBatch(t.Context(), client, resource.Families, familyHandles, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			fullBaseline := []resource.Object{}
			for _, handle := range familyHandles {
				fullBaseline = append(fullBaseline, stored[handle])
			}
			queried, err := resource.FamiliesForPeople(t.Context(), client, handles)
			if err != nil || !reflect.DeepEqual(queried, fullBaseline) {
				t.Fatal("membership queries changed native snapshots, privacy or asymmetric links", handles, queried, fullBaseline, err)
			}
			for _, broad := range []bool{false, true} {
				selected := slices.Clone(handles)
				if broad {
					// Unmatched selectors force the broad read without changing
					// which native family memberships should be visible.
					for i := range 65 {
						selected = append(selected, fmt.Sprintf("unmatched-%d", i))
					}
				}
				hints, err := resource.FamilyMembershipsForPeople(t.Context(), client, selected, len(selected))
				if err != nil || len(hints) != len(baseline) {
					t.Fatal("adaptive hints changed native membership coverage", broad, hints, err)
				}
				for i, hint := range hints {
					family := baseline[i]
					if hint.Handle != family.Str("handle") || hint.Father != family.Str("father_handle") || hint.Mother != family.Str("mother_handle") || !slices.Equal(hint.Children, resource.ReferenceHandles(family, "child_ref_list")) {
						t.Fatal("adaptive hints changed privacy or asymmetric links", broad, hint, family)
					}
				}
			}
		}
	}
}

func nativeFamilyMembersBaseline(ctx context.Context, client *gramps.Client, people []string) ([]resource.Object, error) {
	collection, err := resource.ReadCollection(ctx, client, "families/", url.Values{"pagesize": {"500"}, "keys": {"handle,father_handle,mother_handle,child_ref_list"}})
	if err != nil {
		return nil, err
	}
	records := []resource.Object{}
	for _, family := range collection.Records {
		members := append([]string{family.Str("father_handle"), family.Str("mother_handle")}, resource.ReferenceHandles(family, "child_ref_list")...)
		if slices.ContainsFunc(members, func(handle string) bool { return slices.Contains(people, handle) }) {
			records = append(records, family)
		}
	}
	slices.SortFunc(records, func(a, b resource.Object) int { return strings.Compare(a.Str("handle"), b.Str("handle")) })
	return records, nil
}

func TestNativePersonMatchFamilyEnrichmentContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	child := s.written(t, "", "people", "create", "--given", "Alice", "--surname", "Example")
	father := s.written(t, "", "people", "create", "--given", "Dad")
	s.command(t, "", "families", "create", "--father", father.Str("handle"), "--child", child.Str("handle"))
	db := rootsmagicfake.New(t)
	branch := filepath.Join(t.TempDir(), "branch.json")
	s.command(t, "", "collection", "extract", db, "--person", "person:1", "--ancestors", "1", "--output", branch)
	path := filepath.Join(t.TempDir(), "matches.json")
	s.command(t, "", "import", "match", branch, "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range mapping.Records {
		if record.Source == "person:1" {
			if record.Action != "unresolved" || len(record.Candidates) != 1 || record.Candidates[0].Handle != child.Str("handle") || !slices.Equal(record.Candidates[0].Relatives, []string{"Dad"}) {
				t.Fatal("native scoped lookup changed person-match review or relatives", record)
			}
			return
		}
	}
	t.Fatal("selected person was not matched")
}

func TestNativeFamilyMembershipPerformance(t *testing.T) {
	requireContract(t, "GRMPS_PERFORMANCE")
	s := startServer(t)
	father := s.written(t, "", "people", "create", "--given", "Father")
	child := s.written(t, "", "people", "create", "--given", "Child")
	s.command(t, "", "families", "create", "--father", father.Str("handle"), "--child", child.Str("handle"))
	children := []string{child.Str("handle")}
	for start := 0; start < 1000; start += 25 {
		people, families := []resource.Object{}, []resource.Object{}
		for i := start; i < start+25; i++ {
			handle := fmt.Sprintf("%032x", i+10001)
			children = append(children, handle)
			people = append(people, resource.Object{"_class": "Person", "handle": handle, "gramps_id": fmt.Sprintf("Itest%04d", i), "primary_name": resource.Object{"_class": "Name", "first_name": "Synthetic", "surname_list": []any{}}, "gender": 0})
			families = append(families, resource.Object{"_class": "Family", "handle": fmt.Sprintf("%032x", i+1), "gramps_id": fmt.Sprintf("Ftest%04d", i), "child_ref_list": []any{resource.Object{"_class": "ChildRef", "ref": handle}}})
		}
		for _, rows := range [][]resource.Object{people, families} {
			body, _ := resource.Encode(rows)
			if _, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "objects/", Body: body}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, selection := range []struct {
		name  string
		count int
	}{{"narrow", 1}, {"one-batch", 64}, {"quarter", 256}, {"half", 501}, {"broad", 1001}} {
		var expected []resource.FamilyMembership
		for _, strategy := range []string{"catalog", "scoped", "adaptive"} {
			// An unrelated synthetic note changes the native database cache
			// revision before each strategy. Its mutation is outside timings;
			// the two reads then measure genuinely cold and warm responses.
			*s.observe = nil
			marker := resource.Object{"_class": "Note", "gramps_id": "Ncache-" + selection.name + "-" + strategy, "text": resource.Object{"string": "performance cache marker", "tags": []any{}}, "type": "General"}
			body, err := resource.Encode([]resource.Object{marker})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "objects/", Body: body}); err != nil {
				t.Fatal(err)
			}
			for _, cache := range []string{"cold", "warm"} {
				requests := 0
				var bytes int64
				*s.observe = func(metric gramps.RequestMetric) { requests++; bytes += metric.Bytes }
				runtime.GC()
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				started := time.Now()
				var records []resource.Object
				var hints []resource.FamilyMembership
				var err error
				if strategy == "adaptive" {
					hints, err = resource.FamilyMembershipsForPeople(t.Context(), s.client, children[:selection.count], len(children)+1)
				} else {
					if strategy == "catalog" {
						records, err = nativeFamilyMembersBaseline(t.Context(), s.client, children[:selection.count])
					} else {
						records, err = resource.FamiliesForPeople(t.Context(), s.client, children[:selection.count])
					}
					hints = []resource.FamilyMembership{}
					for _, family := range records {
						hints = append(hints, resource.FamilyMembership{Handle: family.Str("handle"), Father: family.Str("father_handle"), Mother: family.Str("mother_handle"), Children: resource.ReferenceHandles(family, "child_ref_list")})
					}
				}
				elapsed := time.Since(started)
				runtime.ReadMemStats(&after)
				if err != nil || len(hints) != selection.count {
					t.Fatal("membership lookup did not return the selected families", len(hints), err)
				}
				if expected == nil {
					expected = hints
				} else if !reflect.DeepEqual(expected, hints) {
					t.Fatal("membership strategy changed native enrichment hints", selection.name, strategy)
				}
				t.Logf("selection=%s strategy=%s cache=%s requests=%d bytes=%d allocated=%d elapsed=%s", selection.name, strategy, cache, requests, bytes, after.TotalAlloc-before.TotalAlloc, elapsed)
			}
		}
	}
}
