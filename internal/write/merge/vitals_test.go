package merge

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func mergePersonFixture(t *testing.T, text string) resource.Object {
	t.Helper()
	var person resource.Object
	if err := jsoninput.Decode([]byte(text), &person); err != nil {
		t.Fatal(err)
	}
	return person
}

func TestMergeVitalSelectionsUseHandlesAndRetainExplicitConflicts(t *testing.T) {
	for _, test := range []struct {
		name, first, second, want, origin string
		conflict                          bool
	}{
		{"both unset", `{"birth_ref_index":-1}`, `{"birth_ref_index":-1}`, "", "unset", false},
		{"inherit", `{"birth_ref_index":-1}`, `{"birth_ref_index":1,"event_ref_list":[{"ref":"earlier"},{"ref":"birth"}]}`, "birth", "other", false},
		{"keep survivor", `{"birth_ref_index":0,"event_ref_list":[{"ref":"birth"}]}`, `{"birth_ref_index":-1}`, "birth", "survivor", false},
		{"same handle different index", `{"birth_ref_index":0,"event_ref_list":[{"ref":"birth"}]}`, `{"birth_ref_index":1,"event_ref_list":[{"ref":"earlier"},{"ref":"birth"}]}`, "birth", "survivor", false},
		{"conflict", `{"birth_ref_index":0,"event_ref_list":[{"ref":"birth"}]}`, `{"birth_ref_index":0,"event_ref_list":[{"ref":"other-birth"}]}`, "birth", "survivor", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			vitals, err := mergeVitalSelections(mergePersonFixture(t, test.first), mergePersonFixture(t, test.second))
			if err != nil || len(vitals) != 2 || vitals[0].ChosenHandle != test.want || vitals[0].ChosenFrom != test.origin || vitals[0].Conflict != test.conflict {
				t.Fatal(vitals, err)
			}
		})
	}
	for _, invalid := range []string{`{"birth_ref_index":0}`, `{"birth_ref_index":2,"event_ref_list":[{"ref":"birth"}]}`, `{"birth_ref_index":-2}`, `{"birth_ref_index":"broken"}`, `{"birth_ref_index":0,"event_ref_list":[{"role":"Primary"}]}`} {
		if _, err := mergeVitalSelections(mergePersonFixture(t, invalid), resource.Object{}); err == nil {
			t.Fatal("invalid selection silently treated as unset", invalid)
		}
	}
}

func TestEventMergeBlocksNativeVitalReselection(t *testing.T) {
	lookup := resource.NewLookup(nil)
	for handle, kind := range map[string]string{"a": "Birth", "p": "Birth", "t": "Birth", "r": "Residence", "d": "Death", "bap": "Baptism"} {
		if err := lookup.Remember(resource.Events, resource.Object{"handle": handle, "type": kind}); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name, survivor, person string
		blocked                bool
	}{
		{"collapse reselects an earlier birth", "p", `{"birth_ref_index":2,"death_ref_index":-1,"event_ref_list":[{"ref":"a","role":"Primary"},{"ref":"p","role":"Primary"},{"ref":"t","role":"Primary"}]}`, true},
		{"collapse reselects the merged reference", "p", `{"birth_ref_index":1,"death_ref_index":2,"event_ref_list":[{"ref":"p","role":"Primary"},{"ref":"t","role":"Primary","private":true},{"ref":"d","role":"Primary"}]}`, false},
		{"earlier primary of another type", "p", `{"birth_ref_index":2,"event_ref_list":[{"ref":"r","role":"Primary"},{"ref":"p","role":"Primary"},{"ref":"t","role":"Primary"}]}`, false},
		{"collapse before the merged reference", "p", `{"birth_ref_index":0,"event_ref_list":[{"ref":"t","role":"Primary"},{"ref":"p","role":"Primary"}]}`, false},
		{"merged reference is not a birth", "bap", `{"birth_ref_index":1,"event_ref_list":[{"ref":"bap","role":"Primary"},{"ref":"t","role":"Primary"}]}`, true},
		{"different roles do not collapse", "p", `{"birth_ref_index":2,"event_ref_list":[{"ref":"a","role":"Primary"},{"ref":"p","role":"Witness"},{"ref":"t","role":"Primary"}]}`, false},
		{"unselected reference collapses", "p", `{"birth_ref_index":0,"event_ref_list":[{"ref":"a","role":"Primary"},{"ref":"p","role":"Primary"},{"ref":"t","role":"Primary"}]}`, false},
		{"invalid selection", "p", `{"birth_ref_index":3,"event_ref_list":[{"ref":"t","role":"Primary"}]}`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			person := mergePersonFixture(t, test.person)
			person["handle"] = "i"
			plan := planmodel.MergePlan{Type: resource.Events, Survivor: resource.Object{"handle": test.survivor}, Other: resource.Object{"handle": "t"}, Incoming: []planmodel.MergeIncoming{{Type: resource.People, Record: person}}}
			before, err := resource.Clone(person)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkEventMerge(t.Context(), lookup, &plan); err != nil || (len(plan.Blockers) > 0) != test.blocked || !reflect.DeepEqual(person, before) {
				t.Fatal("event merge vital prediction differs or mutated the review", plan.Blockers, person, err)
			}
		})
	}
}
