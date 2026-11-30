package contract_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func checkNativePerSubjectEventParticipationMetadata(t *testing.T, s session) {
	t.Helper()
	person := s.written(t, "", "people", "create", "--given", "Example participant")
	event := s.written(t, "", "events", "create", "--type", "Birth")
	custom := s.written(t, "", "events", "create", "--type", "birth")
	note := s.written(t, "", "notes", "create", "--text", "Participation evidence")
	source := s.written(t, "", "sources", "create", "--title", "Example participation source")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "Entry 7")
	links := []planmodel.EventLinkInput{
		{To: "person:" + person.Str("handle"), Input: resource.Object{"role": "primary", "private": true, "note_list": []any{note.Str("handle")}, "citation_list": []any{citation.Str("handle")}, "attribute_list": []any{map[string]any{"type": "Age", "value": "7", "private": true}}}},
		{To: "person:" + person.Str("handle"), Input: resource.Object{"role": "Witness", "private": false}},
	}
	request, err := resource.Encode(resource.Object{"operations": []planmodel.Operation{{Type: "event", Ref: event.Str("handle"), EventLinks: links}, {Type: "event", Ref: custom.Str("handle"), EventLinks: []planmodel.EventLinkInput{{To: "person:" + person.Str("handle"), Input: resource.Object{"role": "Primary"}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	s.command(t, string(request), "reconcile", "prepare", "--input", "@-", "--output", path)
	s.command(t, "", "reconcile", "apply", path)
	stored := s.stored(t, resource.People, person.Str("handle"))
	refs := resource.List(stored["event_ref_list"])
	if len(refs) != 3 {
		t.Fatal("native participation count changed", refs)
	}
	if refs[0].Str("role") != "primary" || refs[0]["private"] != true {
		t.Fatal("custom role or private participation changed", refs[0])
	}
	if !slices.Equal(resource.HandleValues(refs[0], "note_list"), []string{note.Str("handle")}) || !slices.Equal(resource.HandleValues(refs[0], "citation_list"), []string{citation.Str("handle")}) {
		t.Fatal("participation evidence lost", refs[0])
	}
	attrs := resource.List(refs[0]["attribute_list"])
	if len(attrs) != 1 || attrs[0].Str("value") != "7" || attrs[0]["private"] != true {
		t.Fatal("participation attribute lost", attrs)
	}
	if refs[1].Str("role") != "Witness" || refs[1]["private"] != false {
		t.Fatal("second role merged with the private reference", refs[1])
	}
	if refs[2].Str("role") != "Primary" || s.stored(t, resource.Events, custom.Str("handle")).Str("type") != "birth" || stored.Str("birth_ref_index") != "-1" {
		t.Fatal("custom source type supplied a built-in birth selection", stored)
	}
}
