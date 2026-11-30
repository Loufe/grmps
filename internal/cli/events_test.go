package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestCitedBirthCreationAndExplicitPrimarySelection(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "events", `{"handle":"old","gramps_id":"E0","type":"Birth"}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"old","role":"Primary","future":9007199254740993}],"future":"keep"}`)
	server.SeedJSON(t, "places", `{"handle":"l1","gramps_id":"P1"}`)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	before := server.Record(resource.People, "p1")
	args := append(slices.Clone(base), "events", "create", "--input", `{"type":"Census","date":"1900"}`, "--type", "Birth", "--date", "about 1880", "--set", "date=1880-02-29", "--place", "P1", "--add", "citation_list=C1", "--to", "person:I1", "--to", "person:p1", "--primary", "birth")
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil {
		t.Fatal(err)
	}
	var preview resource.Object
	if err := jsoninput.Decode([]byte(out), &preview); err != nil {
		t.Fatal(err)
	}
	if len(resource.List(preview["steps"])) != 2 || len(mutations(server.Requests())) != 0 || !strings.Contains(out, `"field":"event_ref_list"`) || !reflect.DeepEqual(before, server.Record(resource.People, "p1")) {
		t.Fatalf("creation preview changed a record or omitted primary selection: %s", out)
	}
	if !strings.Contains(out, `"handle":"created:0"`) || !strings.Contains(out, `"ref":"created:0"`) {
		t.Fatalf("creation preview showed a handle the write will not use: %s", out)
	}
	out, _, err = execute(t, "", args...)
	if err != nil {
		t.Fatal(err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	event, person := server.Record(resource.Events, result.Obj("result").Str("handle")), server.Record(resource.People, "p1")
	refs := resource.List(person["event_ref_list"])
	if event.Str("type") != "Birth" || dates.DateText(event.Obj("date")) != "1880-02-29" || event.Str("place") != "l1" || fmt.Sprint(event["citation_list"]) != "[c1]" || person.Str("birth_ref_index") != "0" || person.Str("death_ref_index") != "-1" || len(refs) != 2 || !reflect.DeepEqual(refs[1], resource.List(before["event_ref_list"])[0]) || refs[0].Str("ref") != event.Str("handle") || fmt.Sprint(result.Obj("result")["linked"]) != "[person:I1]" {
		t.Fatalf("birth lost evidence, alternates or explicit selection: %v, %v, %s", event, person, out)
	}
	start := len(server.Requests())
	out, _, err = execute(t, "", append(base, "people", "attach-event", "I1", "--event", event.Str("gramps_id"), "--primary", "birth")...)
	if err != nil || len(mutations(server.Requests()[start:])) != 0 || !strings.Contains(out, `"outcome":"unchanged"`) {
		t.Fatalf("repeated primary attachment sent a write: %s, %v", out, err)
	}
}

func TestSharedCensusAttachesOnceToEachSubjectWithoutSelectingBirth(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "events", `{"handle":"birth","gramps_id":"E0","type":"Birth"}`)
	for _, json := range []string{
		`{"handle":"p1","gramps_id":"I1","event_ref_list":[{"ref":"birth","role":"Primary"}],"birth_ref_index":0}`,
		`{"handle":"p2","gramps_id":"I2","event_ref_list":[],"birth_ref_index":-1}`,
	} {
		server.SeedJSON(t, "people", json)
	}
	server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","event_ref_list":[],"future":"keep"}`)
	out, _, err := execute(t, "", append(base, "events", "create", "--type", "Census", "--date", "1900", "--to", "person:I1", "--to", "person:I2", "--to", "person:p2", "--result", "record")...)
	if err != nil {
		t.Fatal(err)
	}
	var event resource.Object
	if err := jsoninput.Decode([]byte(out), &event); err != nil {
		t.Fatal(err)
	}
	if len(server.Records(resource.Events)) != 2 || len(resource.List(server.Record(resource.People, "p1")["event_ref_list"])) != 2 || len(resource.List(server.Record(resource.People, "p2")["event_ref_list"])) != 1 || server.Record(resource.People, "p1").Str("birth_ref_index") != "0" || server.Record(resource.People, "p2").Str("birth_ref_index") != "-1" {
		t.Fatal("shared census created duplicates or changed a primary event")
	}
	runtime := write.NewRuntime(server.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	result, err := runtime.AttachEvent(context.Background(), write.EventAttach{Event: event.Str("handle"), Links: eventLinkFlags{To: []string{"family:F1"}, Role: "Family"}.links()})
	if err != nil || !result.Outcome.Verified || resource.List(server.Record(resource.Families, "f1")["event_ref_list"])[0].Str("role") != "Family" || server.Record(resource.Families, "f1").Str("future") != "keep" {
		t.Fatalf("family event runner lost metadata: %v, %v", result, err)
	}
}

func TestInvalidEventAttachmentsDoNotWrite(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","event_ref_list":[]}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Census"}`)
	for _, args := range [][]string{
		{"events", "create", "--type", "Census", "--to", "person:I1", "--primary", "birth"},
		{"events", "create", "--type", "Birth", "--to", "person:I1", "--to", "person:I999"},
		{"events", "create", "--type", "Birth", "--to", "family:F1", "--primary", "birth"},
		{"events", "create", "--type", "Birth", "--primary", "birth"},
		{"events", "create", "--type", "Birth", "--to", "person:I1", "--role", "Witness", "--primary", "birth"},
		{"events", "create", "--to", "person:I1"},
		{"people", "attach-event", "I1", "--event", "E1", "--primary", "birth"},
		{"events", "attach", "E1", "--to", "note:N1"},
		{"events", "attach", "E1", "--to", "person:I1", "--to", "person:I999"},
	} {
		if _, _, err := execute(t, "", append(append([]string{}, base...), args...)...); err == nil || len(mutations(server.Requests())) != 0 {
			t.Fatalf("invalid event attachments wrote: %v, %v", args, err)
		}
	}
}
