package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestPeopleShowRejectsUnsupportedSectionsBeforeHTTP(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	for _, section := range []string{"media", "hierarchy", "participants", "attributes", "provenance", "references", "unknown"} {
		for _, result := range []string{"summary", "record"} {
			_, _, err := execute(t, "", append(base, "people", "show", "I1", "--sections", section, "--result", result)...)
			if err == nil || len(server.Requests()) != 0 {
				t.Fatal("unsupported person section caused HTTP requests", section, result, err, server.Requests())
			}
		}
	}
}

func TestPeopleShowExternalIDs(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{
		"handle": "p1",
		"gramps_id": "I1",
		"primary_name": {"first_name": "Maria"},
		"attribute_list": [
			{"type": "Ancestry ID", "value": "100:1030:200"},
			{"type": {"string": "FamilySearch ID"}, "value": "TEST-123"},
			{"type": "Ancestry ID", "value": "legacy-id"},
			{"type": "Occupation", "value": "Printer"}
		]
	}`)
	want := []resource.Object{
		{"type": "Ancestry ID", "value": "100:1030:200"},
		{"type": "FamilySearch ID", "value": "TEST-123"},
		{"type": "Ancestry ID", "value": "legacy-id"},
	}
	for _, options := range [][]string{nil, {"--sections", "external-ids"}} {
		view := executeImport(t, base, append([]string{"people", "show", "I1"}, options...)...)
		if got := resource.List(view["external_ids"]); !reflect.DeepEqual(got, want) {
			t.Fatal("unexpected external IDs", got)
		}
	}
	names := executeImport(t, base, "people", "show", "I1", "--sections", "names")
	if _, found := names["external_ids"]; found {
		t.Fatal("unselected external IDs appeared in the names view", names)
	}
}

func TestPeopleShowKeepsFactEvidenceAndBatchesLinkedRecords(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","gender":0,"primary_name":{"first_name":"Maria","surname_list":[{"surname":"Sample","primary":true}],"citation_list":["cn"]},"alternate_names":[{"first_name":"Mary","surname_list":[{"surname":"Sample"}],"citation_list":[]}],"citation_list":[],"note_list":["n1"],"family_list":[],"parent_family_list":["f1"],"event_ref_list":[{"ref":"e1","role":"Primary","note_list":[]},{"ref":"e2","role":"Primary","note_list":[]}],"birth_ref_index":0,"death_ref_index":-1,"future":9007199254740993}`)
	server.SeedJSON(t, "people", `{"handle":"father","gramps_id":"I2","primary_name":{"first_name":"Giovanni","surname_list":[{"surname":"Sample"}]}}`)
	server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","type":"Married","father_handle":"father","mother_handle":"","child_ref_list":[{"ref":"p1","frel":"Birth","mrel":"Birth","private":true,"note_list":["n1"],"future":9007199254740993}],"citation_list":[],"event_ref_list":[],"note_list":[]}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","date":{"dateval":[3,2,1883,false],"calendar":0,"modifier":0},"place":"place1","citation_list":["ce"],"note_list":[]}`)
	server.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Baptism","date":{"dateval":[5,2,1883,false],"calendar":0,"modifier":0},"place":"place1","citation_list":["ce"],"note_list":[]}`)
	server.SeedJSON(t, "places", `{"handle":"place1","gramps_id":"P1","title":"Sampletown"}`)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Parish register","pubinfo":"Sampletown, 1883","reporef_list":[{"ref":"r1","call_number":"A 12","media_type":"Book"}]}`)
	server.SeedJSON(t, "repositories", `{"handle":"r1","gramps_id":"R1","name":"Archive","urls":[{"path":"https://example.org/catalogue"}]}`)
	server.SeedJSON(t, "citations", `{"handle":"cn","gramps_id":"C1","source_handle":"s1","page":"Name entry","confidence":3}`)
	server.SeedJSON(t, "citations", `{"handle":"ce","gramps_id":"C2","source_handle":"s1","page":"Folio 12","confidence":2}`)
	server.Seed(t, "notes", resource.Object{"handle": "n1", "gramps_id": "N1", "type": "Research", "text": map[string]any{"string": strings.Repeat("é", 400), "tags": []any{}}})
	out, _, err := execute(t, "", append(base, "people", "show", "I1")...)
	if err != nil {
		t.Fatal(err)
	}
	var summary resource.Object
	if err := jsoninput.Decode([]byte(out), &summary); err != nil {
		t.Fatal(err)
	}
	primary := summary.Obj("primary_name")
	assertPersonFamilyEvidence(t, summary)
	if resource.List(primary["evidence"])[0].Str("page") != "Name entry" || summary.Obj("evidence").Str("total") != "0" {
		t.Fatal("name evidence conflated with person", summary)
	}
	events := resource.List(summary.Obj("events")["records"])
	if len(events) != 2 || events[0].Str("primary") != "birth" || events[1].Str("primary") != "" || events[0].Obj("reference").Str("role") != "Primary" || events[0].Obj("event").Str("date") != "1883-02-03" || events[0].Obj("event")["date_native"] != nil || resource.List(events[0].Obj("event")["evidence"])[0].Obj("source").Str("publication") != "Sampletown, 1883" {
		t.Fatal(events)
	}
	if !strings.Contains(out, "A 12") || !strings.Contains(out, "Giovanni Sample") || !strings.Contains(out, "Sampletown") || resource.List(summary.Obj("notes")["records"])[0]["truncated"] != true {
		t.Fatal(out)
	}
	batches := map[string]int{}
	for _, request := range server.Requests() {
		if request.Query.Has("handles") {
			batches[request.Path]++
		}
	}
	for _, kind := range []string{"events", "places", "citations", "sources", "repositories", "notes", "families", "people"} {
		if batches["/api/"+kind+"/"] != 1 {
			t.Fatalf("%s batch requests: %v", kind, batches)
		}
	}
	selected := executeImport(t, base, "people", "show", "I1", "--sections", "events", "--evidence", "none", "--native-dates")
	event := resource.List(selected.Obj("events")["records"])[0].Obj("event")
	if _, found := event["notes"]; found || event["evidence"] != nil || event.Obj("date_native") == nil || selected["notes"] != nil || selected["families"] != nil {
		t.Fatal("unselected sections must be absent rather than empty", selected)
	}
	out, _, err = execute(t, "", append(base, "people", "show", "I1", "--result", "record")...)
	if err != nil || !strings.Contains(out, "9007199254740993") {
		t.Fatal(out, err)
	}
	assertViewText(t, base, []string{"people", "show", "I1", "--native-dates"},
		[]string{"I1 Maria Sample", "female", "1883-02-03", "Alternate names (1)", "E1", "Sampletown", "Primary", "Giovanni Sample", "Name entry", "Parish register", "A 12"})
}

func assertPersonFamilyEvidence(t *testing.T, summary resource.Object) {
	t.Helper()
	family := resource.List(summary.Obj("families")["records"])[0]
	child := resource.List(family["children"])[0]
	if family.Str("father_handle") != "father" || family.Str("relationship") != "Married" || child.Obj("person").Str("gramps_id") != "I1" || child.Obj("reference")["private"] != true || child.Obj("reference").Str("future") != "9007199254740993" || family["child_references"] != nil || resource.List(child["notes"])[0].Str("gramps_id") != "N1" {
		t.Fatal("person view dropped native family or child-reference fields", family)
	}
}
