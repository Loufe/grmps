package importplan

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func eventCorrectionFixture(t *testing.T) (*grampsfake.Server, collection.Bundle, sourceComparison, map[string]resource.Object) {
	t.Helper()
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "people", `{"handle":"p","primary_name":{"first_name":"Research Alice"},"event_ref_list":[{"ref":"e","role":"Primary","private":true,"note_list":["n"],"citation_list":["c"],"future":"Source-owned reference"}],"birth_ref_index":0,"death_ref_index":-1,"note_list":["n"],"future":{"exact":9007199254740993}}`)
	fake.SeedJSON(t, "events", `{"handle":"e","type":"Birth","description":"Recorded birth","private":false,"citation_list":["c"],"future":"Retain the event"}`)
	oldBundle := collection.Bundle{Version: collection.BundleVersion, Complete: true, Selected: []string{"person:1"},
		Records: []collection.Record{{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}}, {Ref: "event:1", Kind: "event", Label: "Birth", Event: &collection.Event{}}},
		Links:   []collection.Link{{From: "person:1", To: "event:1", Kind: "event"}},
	}
	currentBundle := oldBundle
	currentBundle.Links = nil
	old, err := oldBundle.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	current, err := currentBundle.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	person, event := fake.Record(resource.People, "p"), fake.Record(resource.Events, "e")
	comparison := sourceComparison{old: old, current: current,
		pairs: map[string]string{"person:1": "person:1", "event:1": "event:1"}, reverse: map[string]string{"person:1": "person:1", "event:1": "event:1"},
		strong:     map[string]bool{"person:1": true, "event:1": true},
		matches:    map[string]Match{"person:1": {Source: "person:1", Kind: "person", Action: "existing", Ref: "p"}, "event:1": {Source: "event:1", Kind: "event", Action: "existing", Ref: "e"}},
		oldTargets: map[string]PreviousTarget{"person:1": {Source: "person:1", Kind: "person", Handle: "p", Snapshot: person}, "event:1": {Source: "event:1", Kind: "event", Handle: "e", Snapshot: event}},
	}
	live := map[string]resource.Object{"person/p": fake.Record(resource.People, "p"), "event/e": fake.Record(resource.Events, "e")}
	return fake, currentBundle, comparison, live
}

func TestSourceOwnedEventCorrectionGuardsManualChangesAndPreservesEvidence(t *testing.T) {
	for _, mode := range []string{"unchanged", "manual reference", "manual facts", "manual place", "manual primary", "excluded people"} {
		t.Run(mode, func(t *testing.T) {
			fake, bundle, source, live := eventCorrectionFixture(t)
			switch mode {
			case "manual reference":
				resource.List(live["person/p"]["event_ref_list"])[0]["future"] = "Manual qualification"
			case "manual facts":
				live["event/e"]["description"] = "Research correction"
			case "manual place":
				live["event/e"]["place"] = "researched-place"
			case "manual primary":
				live["person/p"]["birth_ref_index"] = "-1"
			case "excluded people":
				bundle.Selection.Exclude = []string{"person:2"}
			}
			corrections := source.linkCorrections(bundle, live)
			if len(corrections) != 1 {
				t.Fatal(corrections)
			}
			comparison := Comparison{Complete: true, LinkCorrections: corrections}
			key := corrections[0].Key
			if mode != "unchanged" {
				if corrections[0].Blocked == "" || comparison.validateCorrections([]string{key}) == nil {
					t.Fatal("manual or incompletely covered evidence could be detached", corrections)
				}
				return
			}
			if err := comparison.validateCorrections([]string{key}); err != nil {
				t.Fatal(err)
			}
			for _, keys := range [][]string{{key, key}, {"stale-key"}} {
				if comparison.validateCorrections(keys) == nil {
					t.Fatal("duplicate or unknown correction review accepted", keys)
				}
			}
			comparison.Complete = false
			if comparison.validateCorrections([]string{key}) == nil {
				t.Fatal("incomplete source comparison permitted a correction")
			}
			before := fake.Record(resource.People, "p")
			afterSnapshot, err := resource.Clone(before)
			if err != nil {
				t.Fatal(err)
			}
			plan := planmodel.Reconciliation{Steps: []planmodel.SavedStep{{Type: resource.People, Before: before, After: afterSnapshot}}}
			prepared := Prepared{Corrections: corrections}
			effects, err := prepared.ComposeCorrections(t.Context(), fake.Client(), &plan)
			if err != nil || len(effects) != 1 || len(plan.Steps) != 1 {
				t.Fatal("reviewed correction could not be composed", effects, plan, err)
			}
			after := plan.Steps[0].After
			if after.Str("birth_ref_index") != "-1" || len(resource.List(after["event_ref_list"])) != 0 || after.Obj("primary_name").Str("first_name") != "Research Alice" || after.Obj("future").Str("exact") != "9007199254740993" || !reflect.DeepEqual(after["note_list"], before["note_list"]) {
				t.Fatal("detachment changed research or unrelated evidence", after)
			}
			if !reflect.DeepEqual(before, fake.Record(resource.People, "p")) || fake.Record(resource.Events, "e") == nil {
				t.Fatal("correction preparation wrote or deleted a record")
			}
			stale, err := resource.Clone(before)
			if err != nil {
				t.Fatal(err)
			}
			stale["future"] = "Intervening research"
			plan.Steps[0].Before = stale
			if _, err := prepared.ComposeCorrections(t.Context(), fake.Client(), &plan); err == nil {
				t.Fatal("stale prepared owner accepted a correction")
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("correction composition sent a mutation", request)
				}
			}
		})
	}
}

func TestChildRelationshipCorrectionRetainsReferenceEvidence(t *testing.T) {
	for _, manual := range []bool{false, true} {
		t.Run(map[bool]string{false: "reviewed source change", true: "manual evidence change"}[manual], func(t *testing.T) {
			oldBundle := collection.Bundle{Version: collection.BundleVersion, Complete: true, Selected: []string{"person:1"},
				Records: []collection.Record{{Ref: "family:1", Kind: "family"}, {Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}}},
				Links:   []collection.Link{{From: "family:1", To: "person:1", Kind: "child", Child: &collection.ChildLink{Father: collection.ChildRelation{Type: "Birth"}, Mother: collection.ChildRelation{Type: "Birth"}}}},
			}
			currentBundle := oldBundle
			currentBundle.Links = []collection.Link{{From: "family:1", To: "person:1", Kind: "child", Child: &collection.ChildLink{Father: collection.ChildRelation{Type: "Adopted"}, Mother: collection.ChildRelation{Type: "Birth"}}}}
			old, err := oldBundle.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			current, err := currentBundle.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			var before resource.Object
			if err := jsoninput.Decode([]byte(`{"handle":"f","child_ref_list":[{"ref":"p","frel":"Birth","mrel":"Birth","private":true,"citation_list":["c"],"note_list":["n"],"future":"Retain qualification"}]}`), &before); err != nil {
				t.Fatal(err)
			}
			live, err := resource.Clone(before)
			if err != nil {
				t.Fatal(err)
			}
			if manual {
				resource.List(live["child_ref_list"])[0]["future"] = "Manually researched qualification"
			}
			source := sourceComparison{old: old, current: current, pairs: map[string]string{"family:1": "family:1"}, strong: map[string]bool{"family:1": true, "person:1": true},
				matches:    map[string]Match{"family:1": {Action: "existing", Ref: "f"}, "person:1": {Action: "existing", Ref: "p"}},
				oldTargets: map[string]PreviousTarget{"family:1": {Handle: "f", Snapshot: before}, "person:1": {Handle: "p"}},
			}
			corrections := source.linkCorrections(currentBundle, map[string]resource.Object{"family/f": live})
			if len(corrections) != 1 || corrections[0].Kind != "relationship" || corrections[0].After.Str("frel") != "Adopted" || len(corrections[0].After) != 1 || !reflect.DeepEqual(corrections[0].Before, resource.List(before["child_ref_list"])[0]) {
				t.Fatal("relationship proposal changed or lost reference evidence", corrections)
			}
			if (corrections[0].Blocked != "") != manual {
				t.Fatal("manual reference evidence was not protected", corrections)
			}
		})
	}
}
