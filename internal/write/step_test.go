package write

import (
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestPreviewSummarizesUnchangedPersonEventReferences(t *testing.T) {
	people := resource.People
	before, _ := resource.Clone(resource.Object{"handle": "p1", "gramps_id": "I1", "note_list": []any{}, "birth_ref_index": 0, "death_ref_index": -1, "event_ref_list": []any{map[string]any{"ref": "e1", "role": "Primary"}}})
	noteOnly, _ := resource.Clone(before)
	noteOnly["note_list"] = []any{"n1"}
	reordered, _ := resource.Clone(before)
	reordered["event_ref_list"] = []any{map[string]any{"ref": "e1", "role": "Primary"}, map[string]any{"ref": "e2", "role": "Primary"}}
	preview, err := Preview([]Step{{Type: people, Before: before, After: noteOnly}, {Type: people, Before: before, After: reordered}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := resource.Encode(preview)
	if err != nil {
		t.Fatal(err)
	}
	var decoded resource.Object
	if err := jsoninput.Decode(data, &decoded); err != nil {
		t.Fatal(err)
	}
	steps := resource.List(decoded["steps"])
	summary := steps[0].Obj("person_invariants")
	if summary["event_ref_list"] != nil || summary.Obj("event_references").Str("count") != "1" || summary.Obj("event_references")["unchanged"] != true || summary.Str("birth_ref_index") != "0" {
		t.Fatal("a note-only person preview repeated unchanged event references", summary)
	}
	full := steps[1].Obj("person_invariants")
	if len(resource.List(full["event_ref_list"])) != 2 || full["event_references"] != nil {
		t.Fatal("an event-reference change hid the resulting references", full)
	}
}
