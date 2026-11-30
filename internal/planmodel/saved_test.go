package planmodel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestSavedReconciliationKeepsBodyApartFromProgress(t *testing.T) {
	plan := populatedReconciliation()
	plan.FamiliesCompleted, plan.MergesCompleted = 1, 1
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(data, &sections); err != nil || len(sections) != 3 || sections["body"] == nil || sections["progress"] == nil || sections["version"] == nil {
		t.Fatalf("saved plan sections %s %v", data, err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(sections["body"], &body); err != nil || len(body) != 3 || body["provenance"] == nil {
		t.Fatalf("body holds more than the binding and provenance: %s %v", sections["body"], err)
	}
	var loaded Reconciliation
	if err := jsoninput.DecodeStrict(data, &loaded); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(loaded)
	if err != nil || !bytes.Equal(data, again) {
		t.Fatalf("saved plan did not round-trip every field:\n%s\n%s %v", data, again, err)
	}
	var old Reconciliation
	want := fmt.Sprintf("unsupported reconciliation plan version 7 (expected %d);", ReconciliationVersion)
	if err := jsoninput.DecodeStrict([]byte(`{"version":7,"server":"s","steps":[]}`), &old); err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatal("another version was not reported before its unknown fields", err)
	}
}

func TestSavedReconciliationEncodingIsStable(t *testing.T) {
	incomplete := false
	plan := Reconciliation{
		ReconciliationBody: ReconciliationBody{Server: "https://gramps.example.invalid", Tree: "tree", Provenance: &ImportProvenance{Format: "gedcom", SHA256: "def"}},
		ReconciliationProgress: ReconciliationProgress{
			Limits: PlanLimits{MaxRecordChanges: 25, MaxImageUploads: 5}, Steps: []SavedStep{{Type: resource.Notes, After: resource.Object{"handle": "n1"}}}, Completed: 1,
			Results: map[string]ResultReference{"note": {Type: "note", Handle: "n1"}}, Guards: []resource.RecordSnapshot{},
			Families: []SavedFamily{{After: resource.Object{"handle": "f1"}}}, FamiliesCompleted: 1, Uploads: []SavedUpload{{Placeholder: "m1"}},
			Merges: []SavedMerge{{Type: resource.People, Outcome: &Outcome{Outcome: "merged", Affected: []Record{{Type: "person", Handle: "p2", Outcome: "deleted", Verified: true}}, Verified: true}}}, MergesCompleted: 1, NativeEffects: []RecordEffect{{Type: resource.People, Handle: "p1"}}, NativeDiffComplete: &incomplete,
			Pending: &PendingWrite{Target: PendingTarget{Phase: PendingFamilies, Type: resource.Families, Handle: "f1"}, Outcome: Outcome{Outcome: "uncertain"}},
		},
	}
	for _, tc := range []struct {
		plan Reconciliation
		want string
	}{
		{plan, `{"version":12,"body":{"server":"https://gramps.example.invalid","tree":"tree","provenance":{"format":"gedcom","sha256":"def","mappings":null,"omissions":null,"baseline":null,"baseline_sha256":"","reviewed_changes":null}},"progress":{"limits":{"max_record_changes":25,"max_image_uploads":5},"steps":[{"type":"notes","after":{"handle":"n1"}}],"completed":1,"results":{"note":{"type":"note","handle":"n1"}},"guards":[],"families":[{"before":null,"after":{"handle":"f1"},"people":null}],"families_completed":1,"uploads":[{"placeholder":"m1","file":"","sha256":"","bytes":0,"mime":"","sent":false,"verified":false}],"merges":[{"type":"people","survivor":"","survivor_id":"","other":"","other_id":"","accepted_discards":null,"record_changes":0,"outcome":{"outcome":"merged","affected":[{"type":"person","handle":"p2","outcome":"deleted","verified":true}],"verified":true}}],"merges_completed":1,"native_effects":[{"type":"people","handle":"p1","before":null,"after":null}],"native_diff_complete":false,"pending":{"target":{"phase":"families","index":0,"type":"families","handle":"f1"},"outcome":{"outcome":"uncertain","affected":null,"verified":false}}}}`},
		{Reconciliation{}, `{"version":12,"body":{"server":"","tree":""},"progress":{"limits":{"max_record_changes":0,"max_image_uploads":0},"steps":null,"completed":0,"results":null,"guards":null,"families_completed":0,"merges_completed":0}}`},
	} {
		data, err := json.Marshal(tc.plan)
		if err != nil || string(data) != tc.want {
			t.Fatalf("saved plan encoding changed:\n%s\n%s %v", data, tc.want, err)
		}
		body, err := EncodeBody(tc.plan.ReconciliationBody)
		if err != nil {
			t.Fatal(err)
		}
		if saved, err := EncodeSaved(body, tc.plan.ReconciliationProgress); err != nil || string(saved) != tc.want+"\n" {
			t.Fatalf("checkpoint encoding differs from the saved plan:\n%s %v", saved, err)
		}
	}
}

func TestImportIdentitiesResolveVerifiedMediaUploadsWithoutChangingTheBody(t *testing.T) {
	plan := Reconciliation{
		Provenance: &ImportProvenance{Mappings: []ImportIdentity{{Source: "media:1", Kind: "media", Handle: "placeholder"}, {Source: "media:2", Kind: "media", Handle: "unsent"}}},
		Uploads:    []SavedUpload{{Placeholder: "placeholder", Handle: "m1", Verified: true}, {Placeholder: "unsent"}},
	}
	identities := plan.ImportIdentities()
	if identities[0].Handle != "m1" || identities[1].Handle != "unsent" || plan.Provenance.Mappings[0].Handle != "placeholder" {
		t.Fatal("verified upload binding was not applied to identities alone", identities, plan.Provenance.Mappings)
	}
}
