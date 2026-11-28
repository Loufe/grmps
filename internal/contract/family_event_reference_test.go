package contract_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestFamilyEventReferenceReconciliationContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	parent := s.written(t, "", "people", "create", "--given", "Parent")
	family := s.written(t, "", "families", "create", "--father", parent.Str("handle"))
	source := s.written(t, "", "sources", "create", "--title", "Register")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "42")
	note := s.written(t, "", "notes", "create", "--text", "Participation evidence")
	event := s.written(t, "", "events", "create", "--type", "Marriage")
	patch := resource.Object{"event_ref_list": []resource.Object{{"ref": event.Str("handle"), "role": "Family", "private": true, "citation_list": []string{citation.Str("handle")}, "note_list": []string{note.Str("handle")}, "attribute_list": []resource.Object{{"type": "Status", "value": "Reviewed", "private": false, "citation_list": []string{citation.Str("handle")}}}}}}
	body, err := resource.Encode(patch)
	if err != nil {
		t.Fatal(err)
	}
	s.command(t, string(body), "families", "edit", family.Str("handle"), "--input", "@-")
	refs := resource.List(s.stored(t, resource.Families, family.Str("handle"))["event_ref_list"])
	if len(refs) != 1 || len(refs[0]["citation_list"].([]any)) != 1 {
		t.Fatal("native fixture lost event reference citations", refs)
	}
	want, _ := resource.Clone(refs[0])
	want["role"] = "Witness"
	for i, input := range []resource.Object{
		{"event_ref_list": []resource.Object{want}},
		{"event_ref_list": []resource.Object{{"ref": event.Str("handle"), "role": "Family"}}},
	} {
		request := resource.Object{"operations": []resource.Object{{"type": "family", "ref": family.Str("handle"), "input": input}}}
		body, err := resource.Encode(request)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "plan.json")
		s.command(t, string(body), "reconcile", "prepare", "--input", "@-", "--output", path)
		s.command(t, "", "reconcile", "apply", path)
		stored := resource.List(s.stored(t, resource.Families, family.Str("handle"))["event_ref_list"])
		if i == 1 {
			want["role"] = "Family"
		}
		if len(stored) != 1 || !reflect.DeepEqual(stored[0], want) {
			t.Fatal("complete or partial reconciliation lost retained metadata", stored, want)
		}
		s.command(t, "", "reconcile", "check", path)
	}
}
