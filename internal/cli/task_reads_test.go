package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestTaskFiltersPaginateTheMatchingSet(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	server.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"To Do","text":{"string":"Find register"}}`)
	server.SeedJSON(t, "notes", `{"handle":"other","gramps_id":"N2","type":"Research","text":{"string":"Unrelated"}}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria"},"note_list":["n1","other"]}`)
	for i := range 23 {
		status := "Open"
		if i == 22 {
			status = "Done"
		}
		server.SeedJSON(t, "sources", fmt.Sprintf(`{"handle":"s%d","gramps_id":"S%03d","title":"Task %d","tag_list":["todo"],"note_list":["n1"],"attribute_list":[{"type":"Status","value":"%s"},{"type":"Priority","value":"1"}]}`, i, i, i, status))
	}
	server.SeedJSON(t, "sources", `{"handle":"ordinary","gramps_id":"S099","title":"Other task","tag_list":["todo"],"note_list":["other"],"attribute_list":[{"type":"Status","value":"Blocked"},{"type":"Priority","value":"9"}]}`)
	out, _, err := execute(t, "", append(base, "tasks", "list", "--status", "open", "--priority", "HIGH", "--subject", "person:I1", "--page-size", "10")...)
	if err != nil {
		t.Fatal(err)
	}
	var value resource.Object
	if err := jsoninput.Decode([]byte(out), &value); err != nil {
		t.Fatal(err)
	}
	if value.Str("count") != "10" || value.Str("total") != "22" || value["complete"] != false || value.Str("next_page") != "2" {
		t.Fatal("filtered pagination metadata", value)
	}
	out, _, err = execute(t, "", append(base, "tasks", "list", "--all", "--subject", "person:I1")...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, `"status":"Done"`) || strings.Contains(out, "Other task") {
		t.Fatal("--all changed inclusion or matched unrelated notes", out)
	}
	out, _, err = execute(t, "", append(base, "tasks", "list", "--all", "--subject", "person:I1", "--include-done")...)
	if err != nil || !strings.Contains(out, `"total":23`) || !strings.Contains(out, `"status":"Done"`) {
		t.Fatal("finished inclusion incorrect", out, err)
	}
	out, _, err = execute(t, "", append(base, "tasks", "list", "--status", "Done")...)
	if err != nil || !strings.Contains(out, `"total":1`) {
		t.Fatal("explicit Done filter ignored", out, err)
	}
	assertViewText(t, base, []string{"tasks", "list", "--status", "open", "--page-size", "10"},
		[]string{"Tasks (10)", "S000", "Task 0", "Open", "high", "10 of 22 records, incomplete", "--page 2"})
	start := len(server.Requests())
	for _, flags := range [][]string{{"--status", "Finished"}, {"--priority", "urgent"}, {"--page", "0"}, {"--all", "--page", "2"}} {
		if _, _, err := execute(t, "", append(append(base, "tasks", "list"), flags...)...); err == nil {
			t.Fatal("invalid options accepted", flags)
		}
	}
	if len(server.Requests()) != start {
		t.Fatal("invalid task filter contacted server")
	}
}

func TestTaskReadConfirmsTaskAndShowsSubjects(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	server.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"To Do","text":{"string":"Find register","tags":[]}}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria"},"note_list":["n1"]}`)
	server.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","primary_name":{"first_name":"Anna"},"note_list":["n1"]}`)
	server.SeedJSON(t, "people", `{"handle":"p3","gramps_id":"I3","primary_name":{"first_name":"Rosa"},"note_list":[],"event_ref_list":[{"ref":"e1","note_list":["n1"]}]}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Baptism","date":{"dateval":[0,0,1883,false]},"note_list":["n1"]}`)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Baptism","tag_list":["todo"],"note_list":["n1"],"attribute_list":[{"type":"Status","value":"Open"},{"type":"Priority","value":"5"}],"future":9007199254740993}`)
	server.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Ordinary","tag_list":[]}`)
	out, _, err := execute(t, "", append(base, "tasks", "get", "S1")...)
	if err != nil || !strings.Contains(out, `9007199254740993`) {
		t.Fatal("get lost native task", out, err)
	}
	start := len(server.Requests())
	out, _, err = execute(t, "", append(base, "tasks", "show", "S1")...)
	if err != nil || !strings.Contains(out, `"string":"Find register"`) || !strings.Contains(out, `"gramps_id":"I1"`) || !strings.Contains(out, `"gramps_id":"I2"`) || !strings.Contains(out, `"priority":"medium"`) {
		t.Fatal("show lacks descriptions/subjects", out, err)
	}
	if strings.Contains(out, `"gramps_id":"I3"`) {
		t.Fatal("note shared on an event reference treated as a subject", out)
	}
	if !strings.Contains(out, `"type":"event","handle":"e1","gramps_id":"E1","summary":{`) || !strings.Contains(out, `"type":"Baptism"`) {
		t.Fatal("an event subject lost its record type or event type", out)
	}
	people := 0
	for _, request := range server.Requests()[start:] {
		if strings.HasPrefix(request.Path, "/api/people/") {
			people++
		}
	}
	if people != 1 {
		t.Fatal("subjects were not read in one batch", people)
	}
	if _, _, err = execute(t, "", append(base, "tasks", "get", "S2")...); err == nil || !strings.Contains(err.Error(), "not a task") {
		t.Fatal("non-task returned", err)
	}
	assertViewText(t, base, []string{"tasks", "show", "S1"},
		[]string{"S1 Baptism", "Open", "medium", "Descriptions (1)", "Find register", "Subjects (3)", "I1", "Maria", "I2", "Anna", "E1", "Baptism 1883"})
	if len(mutations(server.Requests())) > 0 {
		t.Fatal("task reads wrote records")
	}
}
