package resource

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/identity"
)

func TestExternalIdentityAttributesPreserveEvidenceAndRejectConflicts(t *testing.T) {
	person := Object{"attribute_list": []any{map[string]any{"type": "Occupation", "value": "Mason", "future": "keep"}, map[string]any{"type": map[string]any{"string": "FamilySearch ID"}, "value": "test-123", "citation_list": []any{"evidence"}, "future": "keep"}}}
	before, _ := Clone(person)
	id, _ := identity.ParseExternalIdentity("familysearch", "TEST-123")
	if err := AddPersonExternalIdentity(person, id); err != nil || !reflect.DeepEqual(before, person) {
		t.Fatal("repeated identifier changed evidence", person, err)
	}
	other, _ := identity.ParseExternalIdentity("familysearch", "ABCD-123")
	if err := AddPersonExternalIdentity(person, other); err == nil {
		t.Fatal("conflicting identifier accepted")
	}
	ancestry, _ := identity.ParseExternalIdentity("ancestry", "100:1030:200")
	if err := AddPersonExternalIdentity(person, ancestry); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(List(before["attribute_list"]), List(person["attribute_list"])[:2]) {
		t.Fatal("unrelated attributes changed")
	}
	otherTree, _ := identity.ParseExternalIdentity("ancestry", "101:1030:201")
	if err := AddPersonExternalIdentity(person, otherTree); err != nil {
		t.Fatal("different Ancestry tree rejected", err)
	}
}

func identityPerson(handle string, identities ...string) Object {
	attrs := []any{}
	for _, identity := range identities {
		provider, value, _ := strings.Cut(identity, "=")
		attrs = append(attrs, map[string]any{"type": provider, "value": value, "future": "retain"})
	}
	return Object{"handle": handle, "attribute_list": attrs}
}

func TestIdentityIndexIsolatesMalformedAndConflictingNamespaces(t *testing.T) {
	clean := identityPerson("clean", "FamilySearch ID=ABCD-123")
	conflicting := identityPerson("conflicting", "Ancestry ID=100:1030:200", "Ancestry ID=101:1030:200", "FamilySearch ID=TEST-123")
	malformed := identityPerson("malformed", "FamilySearch ID=invalid", "FamilySearch ID=WXYZ-123")
	index := ExternalIdentityIndex([]Object{clean, conflicting, malformed})
	if len(index.Diagnostics) != 2 || index.Diagnostics[0].Handle != "conflicting" || index.Diagnostics[1].Handle != "malformed" {
		t.Fatal("missing per-person diagnostics", index.Diagnostics)
	}
	for _, test := range []struct{ provider, value, handle string }{
		{"familysearch", "ABCD-123", "clean"},
		{"familysearch", "TEST-123", "conflicting"},
		{"familysearch", "NONE-123", ""},
	} {
		id, _ := identity.ParseExternalIdentity(test.provider, test.value)
		owner, err := ResolveExternalIdentities(index, []identity.ExternalIdentity{id})
		if err != nil || owner.Str("handle") != test.handle {
			t.Fatal("unrelated identity was blocked", test, owner, err)
		}
	}
	for _, test := range []struct{ provider, value string }{
		{"ancestry", "100:1030:200"},
		{"ancestry", "101:1030:200"},
		{"familysearch", "WXYZ-123"},
	} {
		id, _ := identity.ParseExternalIdentity(test.provider, test.value)
		if _, err := ResolveExternalIdentities(index, []identity.ExternalIdentity{id}); err == nil {
			t.Fatal("unsafe identity resolved", test)
		}
	}
}

func TestExternalIdentityEditsPreserveUnrelatedProblems(t *testing.T) {
	before := identityPerson("person", "FamilySearch ID=invalid", "Ancestry ID=bad:1030:200")
	after, _ := Clone(before)
	id, _ := identity.ParseExternalIdentity("ancestry", "100:1030:201")
	if err := AddPersonExternalIdentity(after, id); err != nil {
		t.Fatal("another provider/tree prevented a valid addition", err)
	}
	lookup := NewPlanningLookup(nil)
	lookup.identityOwners = ExternalIdentityIndex([]Object{before, identityPerson("unrelated", "FamilySearch ID=also invalid")})
	if err := lookup.CheckPersonExternalIdentities(t.Context(), before, after); err != nil {
		t.Fatal("unrelated malformed attribute blocked identity edit", err)
	}
	if !reflect.DeepEqual(List(before["attribute_list"]), List(after["attribute_list"])[:2]) {
		t.Fatal("existing evidence changed")
	}
	for _, test := range []struct{ provider, value string }{{"familysearch", "TEST-123"}, {"ancestry", "100:1030:200"}} {
		id, _ := identity.ParseExternalIdentity(test.provider, test.value)
		if err := AddPersonExternalIdentity(after, id); err == nil {
			t.Fatal("affected namespace bypassed review", test)
		}
	}
	occupation, _ := Clone(before)
	occupation["attribute_list"] = append(occupation["attribute_list"].([]any), map[string]any{"type": "Occupation", "value": "Mason"})
	if err := lookup.CheckPersonExternalIdentities(t.Context(), before, occupation); err != nil {
		t.Fatal("unrelated attribute edit required identity repair", err)
	}
	invalid := identityPerson("new", "FamilySearch ID=invalid")
	if err := lookup.CheckPersonExternalIdentities(t.Context(), nil, invalid); err == nil {
		t.Fatal("new malformed identity accepted")
	}
}

func TestIdentityRepairUpdatesPlannedOwnersAndDiagnostics(t *testing.T) {
	before := identityPerson("person", "FamilySearch ID=TEST-123", "FamilySearch ID=ABCD-123")
	after := identityPerson("person", "FamilySearch ID=TEST-123")
	lookup := NewPlanningLookup(nil)
	lookup.found[lookupKey{People, referenceHandle, "person"}] = before
	lookup.identityOwners = ExternalIdentityIndex([]Object{before})
	if err := lookup.CheckPersonExternalIdentities(t.Context(), before, after); err != nil {
		t.Fatal("repair was blocked by its own old conflicts", err)
	}
	if err := lookup.Remember(People, after); err != nil {
		t.Fatal(err)
	}
	if len(lookup.identityOwners.Diagnostics) != 0 {
		t.Fatal("repaired diagnostics survived the planned overlay", lookup.identityOwners.Diagnostics)
	}
	for _, test := range []struct{ value, handle string }{{"TEST-123", "person"}, {"ABCD-123", ""}} {
		id, _ := identity.ParseExternalIdentity("familysearch", test.value)
		owner, err := ResolveExternalIdentities(lookup.identityOwners, []identity.ExternalIdentity{id})
		if err != nil || owner.Str("handle") != test.handle {
			t.Fatal("repair retained stale identity owners", test, owner, err)
		}
	}
}

func TestIdentityIndexReplacementClearsOldScopes(t *testing.T) {
	person := identityPerson("person", "FamilySearch ID=TEST-123", "FamilySearch ID=TEST-123", "Ancestry ID=100:1030:200", "Ancestry ID=101:1030:200")
	unrelated := identityPerson("unrelated", "FamilySearch ID=WXYZ-123", "FamilySearch ID=invalid")
	index := ExternalIdentityIndex([]Object{person, unrelated})
	queries := []struct{ provider, value string }{
		{"familysearch", "TEST-123"},
		{"ancestry", "100:1030:200"},
		{"ancestry", "101:1030:200"},
		{"ancestry", "100:1030:201"},
	}
	blocked, err := identity.ParseExternalIdentity("familysearch", "WXYZ-123")
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name       string
		attributes []string
		ownedID    string
	}{
		{"change tree", []string{"Ancestry ID=100:1030:201"}, "100:1030:201"},
		{"remove all", nil, ""},
		{"reuse old identifier", []string{"FamilySearch ID=TEST-123"}, "TEST-123"},
	} {
		t.Run(step.name, func(t *testing.T) {
			index.replace(identityPerson("person", step.attributes...))
			for _, query := range queries {
				id, err := identity.ParseExternalIdentity(query.provider, query.value)
				if err != nil {
					t.Fatal(err)
				}
				owner, err := ResolveExternalIdentities(index, []identity.ExternalIdentity{id})
				want := ""
				if query.value == step.ownedID {
					want = "person"
				}
				if err != nil || owner.Str("handle") != want {
					t.Fatalf("owner of %s: got %v, %v; want %q", query.value, owner, err, want)
				}
			}
			if len(index.Diagnostics) != 1 || index.Diagnostics[0].Handle != "unrelated" {
				t.Fatal("replacement changed unrelated diagnostics", index.Diagnostics)
			}
			if _, err := ResolveExternalIdentities(index, []identity.ExternalIdentity{blocked}); err == nil {
				t.Fatal("replacement unblocked an unrelated identity")
			}
		})
	}
}

func TestResolveExternalIdentityAmbiguity(t *testing.T) {
	a := Object{"handle": "a"}
	b := Object{"handle": "b"}
	fs, _ := identity.ParseExternalIdentity("familysearch", "TEST-123")
	an, _ := identity.ParseExternalIdentity("ancestry", "100:1030:200")
	for _, owners := range []map[string][]Object{{fs.Key(): {a, b}}, {fs.Key(): {a}, an.Key(): {b}}} {
		index := &IdentityIndex{owners: owners}
		if _, err := ResolveExternalIdentities(index, []identity.ExternalIdentity{fs, an}); err == nil {
			t.Fatal("ambiguous identity resolved")
		}
	}
	for _, bad := range []identity.ExternalIdentity{{Provider: "familysearch", ID: "https://example.invalid"}, {Provider: "ancestry", ID: "100"}, {Provider: "ancestry", ID: "100:1030:0"}, {Provider: "familysearch", Tree: "other", ID: "TEST-123"}} {
		if _, err := ResolveExternalIdentities(nil, []identity.ExternalIdentity{bad}); err == nil {
			t.Fatal("invalid identity accepted", bad)
		}
	}
}
