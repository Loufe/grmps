package importplan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestPrepareRetainsIncomingEventDetailsAsOwnedEvidence(t *testing.T) {
	for _, attached := range []bool{false, true} {
		t.Run(map[bool]string{false: "new details", true: "existing private formatted note"}[attached], func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "events", `{"handle":"e","type":"Birth","description":"Researched description","private":true,"note_list":[],"citation_list":["c"],"future":{"exact":9007199254740993}}`)
			fake.SeedJSON(t, "notes", `{"handle":"n","type":"Source text","private":true,"format":1,"text":{"string":"Source event details:\nLiteral incoming evidence","tags":[{"name":"bold","ranges":[[0,6]]}]},"future":"Retain formatting and privacy"}`)
			if attached {
				event := fake.Record(resource.Events, "e")
				event["note_list"] = []any{"n"}
				fake.Seed(t, "events", event)
			}
			before := fake.Record(resource.Events, "e")
			bundle := collection.Bundle{Version: collection.BundleVersion, Origin: collection.Origin{Format: "test", SHA256: strings.Repeat("a", 64)}, Complete: true,
				Records: []collection.Record{{Ref: "event:1", Kind: "event", Label: "Birth", Event: &collection.Event{Description: "Literal incoming evidence"}}},
			}
			mapping := preparationMapping(t, fake, bundle, []Match{{Source: "event:1", Kind: "event", Action: "existing", Ref: "e", Snapshot: before}})
			prepared, err := Prepare(t.Context(), fake.Client(), bundle, mapping, PrepareOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(prepared.Operations) != 2 {
				t.Fatal("event details were lost or duplicated", prepared.Operations)
			}
			event, note := prepared.Operations[0], prepared.Operations[1]
			if event.Ref != "e" || len(event.Input) != 0 || !reflect.DeepEqual(note.To, []string{"event:$" + event.Key}) {
				t.Fatal("evidence replaced researched fields or lost its owner", event, note)
			}
			if attached {
				if note.Ref != "n" || len(note.Input) != 0 {
					t.Fatal("existing formatted evidence was replaced or duplicated", note)
				}
			} else {
				input, err := resource.Clone(note.Input)
				if err != nil || input.Str("type") != "Source text" || input["private"] != true || input.Obj("text").Str("string") != "Source event details:\nLiteral incoming evidence" {
					t.Fatal("source details lost their exact text, type or owner privacy", input, err)
				}
			}
			if !reflect.DeepEqual(before, fake.Record(resource.Events, "e")) {
				t.Fatal("preparation mutated existing research")
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("evidence preparation sent a mutation", request)
				}
			}
		})
	}
}
