package cli

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestBoundedGraphsRelationshipsAndCycles(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"child","gramps_id":"I1","primary_name":{"first_name":"Child"},"parent_family_list":["f1"],"family_list":[]}`)
	server.SeedJSON(t, "people", `{"handle":"father","gramps_id":"I2","primary_name":{"first_name":"Father"},"parent_family_list":["f2"],"family_list":["f1"]}`)
	server.SeedJSON(t, "people", `{"handle":"mother","gramps_id":"I3","primary_name":{"first_name":"Mother"},"parent_family_list":[],"family_list":["f1"]}`)
	server.SeedJSON(t, "people", `{"handle":"grand","gramps_id":"I4","primary_name":{"first_name":"Grandfather"},"parent_family_list":[],"family_list":["f2"]}`)
	server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","father_handle":"father","mother_handle":"mother","type":"Married","child_ref_list":[{"ref":"child","frel":"Adopted","mrel":"Birth"}]}`)
	server.SeedJSON(t, "families", `{"handle":"f2","gramps_id":"F2","father_handle":"grand","mother_handle":"","child_ref_list":[{"ref":"father","frel":"Birth","mrel":"Birth"}]}`)
	out, _, err := execute(t, "", append(base, "people", "ancestors", "I1", "--generations", "1")...)
	if err != nil || !strings.Contains(out, `"complete":false`) || !strings.Contains(out, "Adopted") || strings.Contains(out, "Grandfather") {
		t.Fatalf("bounded ancestors: %s %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "people", "ancestors", "I1", "--generations", "5")...)
	if err != nil || !strings.Contains(out, "Grandfather") || !strings.Contains(out, `"complete":true`) {
		t.Fatalf("ancestors: %s %v", out, err)
	}
	var graph resource.Object
	if err := jsoninput.Decode([]byte(out), &graph); err != nil {
		t.Fatal(err)
	}
	if len(resource.List(graph["nodes"])) != 4 {
		t.Fatal(graph)
	}
	out, _, err = execute(t, "", append(base, "people", "descendants", "I4")...)
	if err != nil || !strings.Contains(out, "Child") || !strings.Contains(out, "Adopted") {
		t.Fatal(out, err)
	}
	out, _, err = execute(t, "", append(base, "people", "relationship", "I1", "I4")...)
	if err != nil || !strings.Contains(out, `"found":true`) || !strings.Contains(out, "Grandfather") {
		t.Fatal(out, err)
	}
	out, _, err = execute(t, "", append(base, "people", "ancestors", "I1", "--max-people", "2")...)
	if err != nil || !strings.Contains(out, `"count":2`) || !strings.Contains(out, `"complete":false`) {
		t.Fatal(out, err)
	}
	assertViewText(t, base, []string{"people", "ancestors", "I1", "--generations", "1"},
		[]string{"Ancestors of I1 Child", "People (3)", "I2", "Adopted", "Incomplete:", "--generations"})
	assertViewText(t, base, []string{"people", "descendants", "I4"},
		[]string{"Descendants of I4 Grandfather", "I1", "child", "Adopted"})
	assertViewText(t, base, []string{"people", "relationship", "I1", "I4"},
		[]string{"I1 Child", "I4 Grandfather", "Path (2)", "→ I2 Father (parent, Adopted, father, F1)"})
	assertViewText(t, base, []string{"people", "relationship", "I1", "I4", "--max-people", "1"},
		[]string{"I1 Child", "I4 Grandfather", "No recorded path found within the search limits.", "--max-people"})
	// A bad historical loop must terminate and must not repeat vertices.
	server.SeedJSON(t, "people", `{"handle":"grand","gramps_id":"I4","primary_name":{"first_name":"Grandfather"},"parent_family_list":["f3"],"family_list":["f2"]}`)
	server.SeedJSON(t, "families", `{"handle":"f3","gramps_id":"F3","father_handle":"child","mother_handle":"","child_ref_list":[{"ref":"grand","frel":"Birth"}]}`)
	out, _, err = execute(t, "", append(base, "people", "ancestors", "I1")...)
	if err != nil {
		t.Fatal(err)
	}
	if err := jsoninput.Decode([]byte(out), &graph); err != nil {
		t.Fatal(err)
	}
	if len(resource.List(graph["nodes"])) != 4 || graph["complete"] != true {
		t.Fatal(graph)
	}
	start := len(server.Requests())
	if _, _, err := execute(t, "", append(base, "people", "ancestors", "I1", "--generations", "0")...); err == nil || len(server.Requests()) != start {
		t.Fatal("invalid bounds contacted server")
	}
}

func TestTimelineDatesEvidenceAndRepeatedContexts(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria"},"event_ref_list":[{"ref":"late","role":"Witness"},{"ref":"early","role":"Primary"},{"ref":"unknown","role":"Primary"}],"family_list":["f1"],"birth_ref_index":1,"death_ref_index":-1}`)
	server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","event_ref_list":[{"ref":"late","role":"Family"}]}`)
	for _, record := range []string{`{"handle":"early","gramps_id":"E1","type":"Birth","date":{"dateval":[0,0,1883,false],"calendar":0,"modifier":3}}`, `{"handle":"late","gramps_id":"E2","type":"Marriage","date":{"dateval":[1,2,1900,false],"calendar":0,"modifier":0,"sortval":2415052}}`, `{"handle":"unknown","gramps_id":"E3","type":"Occupation","date":{"dateval":[0,0,0,false],"calendar":0,"modifier":6,"text":"Unknown"}}`} {
		server.SeedJSON(t, "events", record)
	}
	out, _, err := execute(t, "", append(base, "people", "timeline", "I1")...)
	if err != nil {
		t.Fatal(err)
	}
	var timeline resource.Object
	if err := jsoninput.Decode([]byte(out), &timeline); err != nil {
		t.Fatal(err)
	}
	events := resource.List(timeline["records"])
	if len(events) != 3 || events[0].Str("gramps_id") != "E1" || events[0].Str("date") != "about 1883" || events[2].Str("gramps_id") != "E3" || len(resource.List(events[1]["contexts"])) != 2 {
		t.Fatal(timeline)
	}
	out, _, err = execute(t, "", append(base, "people", "timeline", "I1", "--families=false")...)
	if err != nil {
		t.Fatal(err)
	}
	if err := jsoninput.Decode([]byte(out), &timeline); err != nil {
		t.Fatal(err)
	}
	if len(resource.List(resource.List(timeline["records"])[1]["contexts"])) != 1 {
		t.Fatal("families=false ignored")
	}
}
