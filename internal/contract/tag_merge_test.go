package contract_test

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeTagMergeContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	observed, observer := observeNativeMutationEffects(t, s)
	survivor := s.written(t, "", "tags", "create", "--name", "Research")
	other := s.written(t, "", "tags", "create", "--name", "research")
	person := s.written(t, "", "people", "create", "--given", "Tag subject", "--attribute", "Occupation=Weaver")
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1900", "--to", "person:"+person.Str("handle"), "--primary", "birth")
	s.command(t, "", "events", "create", "--type", "Death", "--date", "1980", "--to", "person:"+person.Str("handle"), "--primary", "death")
	s.command(t, "", "people", "edit", person.Str("handle"), "--add", "tag_list="+other.Str("handle"))
	input, err := resource.Encode(resource.Object{"type": "Research", "text": map[string]any{"string": "Retain the evidence and formatting", "tags": []any{}}, "tag_list": []any{other.Str("handle"), survivor.Str("handle")}})
	if err != nil {
		t.Fatal(err)
	}
	note := s.written(t, string(input), "notes", "create", "--input", "@-")
	personBefore, noteBefore := s.stored(t, resource.People, person.Str("handle")), s.stored(t, resource.Notes, note.Str("handle"))
	preview := observed.command(t, "", "tags", "merge", survivor.Str("handle"), other.Str("handle"), "--dry-run")
	if preview["can_apply"] != true || preview.Str("count") != "2" {
		t.Fatal("tag merge did not review all native backlinks", preview)
	}
	observer.reset()
	result := observed.command(t, "", "tags", "merge", survivor.Str("handle"), other.Str("handle"), "--expect", preview.Str("review_hash"), "--result", "diff")
	assertNativeMutationEffects(t, result, "deleted", map[string]string{"person/" + person.Str("handle"): "updated", "note/" + note.Str("handle"): "updated", "tag/" + other.Str("handle"): "deleted"}, observer, 3)
	for _, before := range []resource.RecordSnapshot{{Type: resource.People, Record: personBefore}, {Type: resource.Notes, Record: noteBefore}} {
		after := s.stored(t, before.Type, before.Record.Str("handle"))
		if !reflect.DeepEqual(after["tag_list"], []any{survivor.Str("handle")}) {
			t.Fatal("native retagging did not deduplicate the survivor", after)
		}
		assertMutationPreservedFields(t, before.Record, after, "tag_list")
	}
}
