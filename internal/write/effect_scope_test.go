package write

import (
	"encoding/base64"
	"github.com/Loufe/grmps/internal/gramps"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestEventRecordChangesBoundEveryBacklinkAndPlannedReference(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Birth"}`)
	fake.SeedJSON(t, "people", `{"handle":"person","gramps_id":"I1","birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"event","role":"Primary"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"witness","gramps_id":"I2","birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"event","role":"Witness"}]}`)
	// A planned reference counts whether its step runs before or after the
	// event edit; a planned state of a live backlink counts once.
	added := resource.Object{"handle": "added", "gramps_id": "I3", "event_ref_list": []any{map[string]any{"ref": "event", "role": "Primary"}}}
	planned := []planmodel.SavedStep{
		{Type: resource.People, After: added},
		{Type: resource.People, Before: fake.Record(resource.People, "person"), After: fake.Record(resource.People, "person")},
		{Type: resource.Events, After: resource.Object{"handle": "event", "gramps_id": "E1", "type": "Residence"}},
	}
	changes, err := EventRecordChanges(t.Context(), fake.Client(), "event", planned)
	if err != nil || changes != 4 {
		t.Fatal("event bound omitted a person the server may recommit", changes, err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("bounding wrote a record", request)
		}
	}
}

func TestBoundedExecutionCountsEveryEventBacklinkBeforeAnyWrite(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Birth"}`)
	// The witness keeps its indices, but the server may still recommit it.
	fake.SeedJSON(t, "people", `{"handle":"witness","gramps_id":"I1","birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"event","role":"Witness"}]}`)
	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["ViewPrivate","EditObject"]}`)) + ".signature"
	fake.AcceptTokens(token)
	writer := fake.WriterWith(gramps.Tokens{Access: token})
	before := fake.Record(resource.Events, "event")
	after, err := resource.Clone(before)
	if err != nil {
		t.Fatal(err)
	}
	after["type"] = "Residence"
	_, err = limitedSession(t, writer, 1).Execute(t.Context(), []Step{{Type: resource.Events, Before: before, After: after}})
	if err == nil || !strings.Contains(err.Error(), "may change up to 2 records") {
		t.Fatal("bounded execution ignored a person backlink", err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("oversized event edit dispatched a native write", request)
		}
	}
}
