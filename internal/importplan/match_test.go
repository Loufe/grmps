package importplan

import (
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/identity"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func TestRecordMatcherSavedIdentityReuse(t *testing.T) {
	for _, tc := range []struct {
		name             string
		kind             string
		key              string
		savedKind        planmodel.Kind
		fingerprint      string
		savedFingerprint string
		count            int
		wantAction       Action
		wantRef          string
		wantPreserved    bool
	}{
		{name: "source reference", kind: "event", key: "bundle/event:1", savedKind: "event", fingerprint: "current", savedFingerprint: "current", wantAction: ActionExisting, wantRef: "saved", wantPreserved: true},
		{name: "external identity", kind: "event", key: "event/familysearch/family-tree/TEST-123", savedKind: "event", fingerprint: "current", savedFingerprint: "current", wantAction: ActionExisting, wantRef: "saved", wantPreserved: true},
		{name: "unique event content", kind: "event", key: "event/content/current", savedKind: "event", fingerprint: "current", savedFingerprint: "current", count: 1, wantAction: ActionExisting, wantRef: "saved", wantPreserved: true},
		{name: "duplicate event content", kind: "event", key: "event/content/current", savedKind: "event", fingerprint: "current", savedFingerprint: "current", count: 2, wantAction: ActionCreate},
		{name: "person content is insufficient", kind: "person", key: "person/content/current", savedKind: "person", fingerprint: "current", savedFingerprint: "current", count: 1, wantAction: ActionUnresolved},
		{name: "wrong saved kind", kind: "event", key: "bundle/event:1", savedKind: "source", fingerprint: "current", savedFingerprint: "current", wantAction: ActionCreate},
		{name: "changed content", kind: "event", key: "bundle/event:1", savedKind: "event", fingerprint: "current", savedFingerprint: "old", wantAction: ActionExisting, wantRef: "saved"},
		{name: "unknown content", kind: "event", key: "bundle/event:1", savedKind: "event", wantAction: ActionExisting, wantRef: "saved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := collection.Record{Ref: tc.kind + ":1", Kind: tc.kind, Identities: []collection.Identity{{ExternalIdentity: identity.ExternalIdentity{Provider: "familysearch", Tree: "family-tree", ID: "TEST-123"}}}}
			rm := recordMatcher{
				origin:       "bundle",
				previous:     map[string][]planmodel.ImportIdentity{tc.key: {{Kind: tc.savedKind, Handle: "saved", Fingerprint: tc.savedFingerprint}}},
				fingerprints: map[string]string{record.Ref: tc.fingerprint},
				counts:       map[string]int{tc.kind + "/" + tc.fingerprint: tc.count},
			}
			entry, err := rm.match(record)
			if err != nil {
				t.Fatal(err)
			}
			if entry.Action != tc.wantAction || entry.Ref != tc.wantRef || entry.Reused != (tc.wantAction == ActionExisting) || entry.Preserved != tc.wantPreserved || len(entry.Candidates) != 0 {
				t.Fatal("saved matching changed reuse or preservation", entry)
			}
		})
	}
}

func TestRecordMatcherSavedChoiceAndExternalIdentityConflicts(t *testing.T) {
	owner, err := resource.Clone(resource.Object{"handle": "owner", "primary_name": resource.Object{"first_name": "Robert", "surname_list": []any{map[string]any{"surname": "Other"}}}, "gender": 1, "attribute_list": []any{map[string]any{"type": "FamilySearch ID", "value": "TEST-123"}}})
	if err != nil {
		t.Fatal(err)
	}
	record := collection.Record{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}, Identities: []collection.Identity{{ExternalIdentity: identity.ExternalIdentity{Provider: "familysearch", Tree: "family-tree", ID: "TEST-123"}}}}
	for _, tc := range []struct {
		name        string
		savedHandle string
		wantAction  Action
		wantError   string
	}{
		{name: "previous choice keeps disagreeing owner", savedHandle: "owner", wantAction: ActionExisting},
		{name: "different previous choice conflicts", savedHandle: "other", wantError: "conflicting saved or external identities"},
		{name: "unreviewed disagreement stays unresolved", wantAction: ActionUnresolved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rm := recordMatcher{
				origin:       "bundle",
				previous:     map[string][]planmodel.ImportIdentity{},
				identities:   resource.ExternalIdentityIndex([]resource.Object{owner}),
				hints:        map[string]personHints{record.Ref: {names: []personName{newPersonName("Alice", "Example")}, sex: "female"}},
				fingerprints: map[string]string{record.Ref: "current"},
			}
			if tc.savedHandle != "" {
				rm.previous["bundle/"+record.Ref] = []planmodel.ImportIdentity{{Kind: "person", Handle: tc.savedHandle, Fingerprint: "current"}}
			}
			entry, err := rm.match(record)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected %q, got %v", tc.wantError, err)
				}
				return
			}
			if err != nil || entry.Action != tc.wantAction {
				t.Fatal("identity precedence changed", entry, err)
			}
			if tc.wantAction == ActionExisting {
				if entry.Ref != "owner" || !entry.Reused || !entry.Preserved || len(entry.Candidates) != 0 {
					t.Fatal("previous owner choice was not preserved", entry)
				}
				return
			}
			if entry.Ref != "" || entry.Reused || entry.Preserved || len(entry.Candidates) != 1 || entry.Candidates[0].Handle != "owner" || !slices.Equal(entry.Candidates[0].Conflicts, []string{"name differs", "sex differs"}) {
				t.Fatal("disagreeing owner did not remain the only candidate", entry)
			}
		})
	}
}
