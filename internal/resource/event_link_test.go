package resource

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestPrimaryEventSelectionPreservesAlternateReferences(t *testing.T) {
	var person Object
	if err := jsoninput.Decode([]byte(`{"birth_ref_index":0,"death_ref_index":1,"event_ref_list":[{"ref":"old-birth","role":"Primary","future":9007199254740993},{"ref":"death","role":"Primary","citation_list":["c1"]},{"ref":"new-birth","role":"Witness","private":true}],"future":"keep"}`), &person); err != nil {
		t.Fatal(err)
	}
	before, _ := Clone(person)
	event := Object{"handle": "new-birth", "type": "Birth"}
	if err := AttachEvent(person, event, Object{"role": "Primary"}, "birth"); err != nil {
		t.Fatal(err)
	}
	refs := List(person["event_ref_list"])
	if len(refs) != 4 || person.Str("birth_ref_index") != "0" || person.Str("death_ref_index") != "2" || !reflect.DeepEqual(refs[1:], List(before["event_ref_list"])) || person.Str("future") != "keep" {
		t.Fatalf("primary selection lost alternate events or metadata: %v", person)
	}
	person, _ = Clone(person)
	before, _ = Clone(person)
	if err := AttachEvent(person, event, Object{"role": "Primary"}, "birth"); err != nil {
		t.Fatal(err)
	}
	person, _ = Clone(person)
	if !reflect.DeepEqual(before, person) {
		t.Fatal("repeated primary selection changed the record")
	}
}

func TestEventAttachmentRejectsAmbiguousAndWrongPrimarySelections(t *testing.T) {
	for _, test := range []struct{ eventType, role, primary string }{
		{"Census", "Primary", "birth"}, {"Birth", "Witness", "birth"}, {"Birth", "Primary", "death"}, {"Birth", "Primary", "both"}, {"Birth", "", ""},
	} {
		if err := AttachEvent(Object{}, Object{"handle": "e1", "type": test.eventType}, Object{"role": test.role}, test.primary); err == nil {
			t.Fatalf("accepted wrong selection: %v", test)
		}
	}
	var person Object
	if err := jsoninput.Decode([]byte(`{"event_ref_list":[{"ref":"e1","role":"Primary","private":true},{"ref":"e1","role":"Primary","private":false}]}`), &person); err != nil {
		t.Fatal(err)
	}
	if err := AttachEvent(person, Object{"handle": "e1", "type": "Birth"}, Object{"role": "Primary"}, "birth"); err == nil {
		t.Fatal("selected an ambiguous reference")
	}
}

func TestNativeParticipationMetadataIsExactAndConflictsDoNotDuplicate(t *testing.T) {
	person := Object{"event_ref_list": []any{map[string]any{"ref": "e", "role": "primary", "private": true, "future": map[string]any{"evidence": "keep"}}}}
	event := Object{"handle": "e", "type": "birth"}
	if err := AttachEvent(person, event, Object{"role": "primary", "private": true}, ""); err != nil {
		t.Fatal(err)
	}
	if len(List(person["event_ref_list"])) != 1 {
		t.Fatal("no-op duplicated the participation", person)
	}
	if err := AttachEvent(person, event, Object{"role": "primary", "private": false}, ""); err == nil {
		t.Fatal("conflicting privacy appended a duplicate reference", person)
	}
	if len(List(person["event_ref_list"])) != 1 || List(person["event_ref_list"])[0].Obj("future").Str("evidence") != "keep" {
		t.Fatal("conflict changed existing evidence", person)
	}
	if err := ValidateEventSelection("birth", "Primary", "birth"); err == nil {
		t.Fatal("custom lowercase event type became built-in Birth")
	}
	if err := ValidateEventSelection("Birth", "primary", "birth"); err == nil {
		t.Fatal("custom lowercase participation became built-in Primary")
	}
}

func TestPrimaryEventAtReadsStoredSelections(t *testing.T) {
	var record Object
	if err := jsoninput.Decode([]byte(`{"birth_ref_index":0,"death_ref_index":2}`), &record); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"birth", "", "death", ""} {
		if got := PrimaryEventAt(record, i); got != want {
			t.Fatalf("reference %d: got %q, want %q", i, got, want)
		}
	}
	if got := PrimaryEventAt(Object{"birth_ref_index": "1", "death_ref_index": "1"}, 1); got != "death" {
		t.Fatalf("a shared selection reported %q, want death", got)
	}
	if got := PrimaryEventAt(Object{"birth_ref_index": nil, "death_ref_index": json.Number("-1")}, 0); got != "" {
		t.Fatalf("unset selections reported %q", got)
	}
}
