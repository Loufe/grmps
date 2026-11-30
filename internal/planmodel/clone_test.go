package planmodel

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/resource"
)

func cloneRecord(handle string) resource.Object {
	return resource.Object{"handle": handle, "change": json.Number("1"), "private": false, "note_list": []any{"n1"}, "primary_name": map[string]any{"first_name": "Ada", "citation_list": []any{"c1"}}}
}

func populatedReconciliation() Reconciliation {
	yes := true
	outcome := func() *Outcome {
		complete := true
		return &Outcome{Outcome: "updated", Affected: []Record{{Type: "person", Handle: "p1", Outcome: "updated", Changed: []string{"note_list"}}}, Recovery: []string{"Inspect person p1"}, DiffComplete: &complete}
	}
	effect := func() RecordEffect {
		return RecordEffect{Type: resource.People, Handle: "p1", Before: cloneRecord("p1"), After: cloneRecord("p1")}
	}
	review := MergePlan{Type: resource.People, Survivor: cloneRecord("p1"), Other: cloneRecord("p2"), Incoming: []MergeIncoming{{Type: resource.Families, Record: cloneRecord("f1"), Paths: []string{"mother_handle"}}}, Discarded: []string{"gender"}, Blockers: []string{"blocked"}, Arguments: resource.Object{"family_merger": false, "nested": map[string]any{"list": []any{"x"}}}, Media: &fileinput.FileDigest{SHA256: "abc", Bytes: 3}, Vitals: []MergeVital{{Field: "birth_ref_index", ChosenHandle: "e1"}}, VitalShifts: []MergeVitalShift{{Field: "death_ref_index", From: 2, To: 1}}, HomePerson: true}
	return Reconciliation{
		Limits:             PlanLimits{MaxRecordChanges: 25, MaxImageUploads: 5},
		NativeEffects:      []RecordEffect{effect()},
		NativeDiffComplete: &yes,
		Pending:            &PendingWrite{Target: PendingTarget{Phase: PendingRecords, Type: resource.People, Handle: "p1"}, Outcome: *outcome()},
		Server:             "https://gramps.example.invalid",
		Tree:               "tree",
		Steps:              []SavedStep{{RecordChanges: 2, Type: resource.People, Before: cloneRecord("p1"), After: cloneRecord("p1"), Ref: "I1", Stored: cloneRecord("p1")}},
		Completed:          1,
		Results:            map[string]ResultReference{"person": {Type: "person", Handle: "p1", GrampsID: "I1"}},
		Guards:             []resource.RecordSnapshot{{Type: resource.Notes, Record: cloneRecord("n1")}},
		Families:           []SavedFamily{{Before: cloneRecord("f1"), After: cloneRecord("f1"), People: []FamilyPerson{{Handle: "p1", List: "family_list", Present: true}}, Stored: cloneRecord("f1")}},
		Uploads:            []SavedUpload{{Placeholder: "m1", File: "scan.png", MIME: "image/png", Original: cloneRecord("m1")}},
		Merges:             []SavedMerge{{Type: resource.People, Survivor: "p1", Other: "p2", Accepted: []string{"gender"}, RecordChanges: 3, Pending: &review, Outcome: outcome(), Diff: []RecordDiff{{RecordRef: resource.RecordRef{Type: "person", Handle: "p1"}, Action: "updated", Changes: []resource.Object{cloneRecord("p1")}}}}},
		Provenance:         &ImportProvenance{Format: "gedcom", SHA256: "def", Mappings: []ImportIdentity{{Source: "person:1", Kind: "person", Handle: "p1", Identities: []resource.Object{{"provider": "example", "id": "TEST-123"}}}}, Omissions: []string{"note:2"}, Baseline: &collection.Bundle{Version: collection.BundleVersion, Selected: []string{"person:1"}, Records: []collection.Record{{Ref: "person:1", Kind: "person", Raw: collection.Row{"PersonID": int64(1), "Given": "Ada"}, Fields: []collection.Field{{Name: "given", Value: "Ada"}}}}, Links: []collection.Link{}, Boundaries: []collection.Boundary{}, Media: []collection.MediaFile{}, Diagnostics: []collection.Diagnostic{}}, ReviewedChanges: []string{"change"}, ReviewedLinks: []string{"link"}},
	}
}

// mutate changes every reachable string, number, flag, list element and map
// in place, so any storage shared with another value becomes visible.
func mutate(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			mutate(v.Elem())
		}
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		switch inner := v.Elem(); inner.Kind() {
		case reflect.Map, reflect.Slice:
			mutate(inner)
		case reflect.String:
			if v.CanSet() {
				v.Set(reflect.ValueOf(inner.String() + "!"))
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				mutate(v.Field(i))
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			mutate(v.Index(i))
		}
	case reflect.Map:
		for _, key := range v.MapKeys() {
			value := reflect.New(v.Type().Elem()).Elem()
			value.Set(v.MapIndex(key))
			mutate(value)
			v.SetMapIndex(key, value)
		}
		if v.Type().Key().Kind() == reflect.String {
			v.SetMapIndex(reflect.ValueOf("mutated").Convert(v.Type().Key()), reflect.New(v.Type().Elem()).Elem())
		}
	case reflect.String:
		if v.CanSet() {
			v.SetString(v.String() + "!")
		}
	case reflect.Int, reflect.Int64:
		if v.CanSet() {
			v.SetInt(v.Int() + 1)
		}
	case reflect.Bool:
		if v.CanSet() {
			v.SetBool(!v.Bool())
		}
	}
}

func TestReconciliationCloneOwnsProgressAndSharesProvenance(t *testing.T) {
	plan := populatedReconciliation()
	original, err := resource.Encode(plan)
	if err != nil {
		t.Fatal(err)
	}
	clone, err := plan.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if copied, err := resource.Encode(clone); err != nil || string(copied) != string(original) {
		t.Fatal("clone differs from the original", err)
	}
	if clone.Provenance != plan.Provenance {
		t.Fatal("clone copied the immutable provenance instead of sharing it")
	}
	// Provenance is immutable after preparation; mutate only the owned values.
	clone.Provenance = nil
	mutate(reflect.ValueOf(&clone).Elem())
	if changed, err := resource.Encode(clone); err != nil || string(changed) == string(original) {
		t.Fatal("mutation did not change the clone", err)
	}
	if after, err := resource.Encode(plan); err != nil || string(after) != string(original) {
		t.Fatal("changing the clone changed the original plan", err)
	}
}

func TestReconciliationCloneKeepsNilAndEmptyValuesDistinct(t *testing.T) {
	plan := Reconciliation{Steps: []SavedStep{{Type: resource.Notes, After: resource.Object{"handle": "n1"}}}, Results: map[string]ResultReference{}, Guards: []resource.RecordSnapshot{}}
	clone, err := plan.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if clone.Steps[0].Before != nil || clone.Steps[0].Stored != nil || clone.Results == nil || clone.Guards == nil || clone.Families != nil || clone.Merges != nil || clone.Provenance != nil || clone.Pending != nil {
		t.Fatal("clone changed nil or empty values", clone)
	}
	if !reflect.DeepEqual(plan, clone) {
		t.Fatal("clone differs from the original", plan, clone)
	}
}
