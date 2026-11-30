package cli

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestPeopleReviewDigestsProfileEvidenceTasksAndFindings(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","gender":1,"primary_name":{"first_name":"Walter*","nick":"Walt","type":"Birth Name","surname_list":[{"surname":"Example","primary":true}],"citation_list":["c1"]},"alternate_names":[{"first_name":"Wally","surname_list":[{"surname":"Example"}],"type":"Also Known As"}],"event_ref_list":[{"ref":"e1","role":"Primary"},{"ref":"e2","role":"Primary","citation_list":["c1"]}],"birth_ref_index":0,"death_ref_index":1,"parent_family_list":["f"],"family_list":[],"note_list":["todo-note","research"]}`)
	fake.SeedJSON(t, "people", `{"handle":"father","gramps_id":"I2","primary_name":{"first_name":"Ezekiel","surname_list":[{"surname":"Example"}]}}`)
	fake.SeedJSON(t, "families", `{"handle":"f","gramps_id":"F1","type":"Married","father_handle":"father","child_ref_list":[{"ref":"p","frel":"Birth","mrel":"Birth","citation_list":["c1"]}],"event_ref_list":[{"ref":"ef","role":"Family"}],"citation_list":[]}`)
	fake.SeedJSON(t, "places", `{"handle":"place","gramps_id":"P1","title":"Exampleton"}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","date":{"dateval":[9,3,1862,false]},"place":"place","citation_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Death","description":"Burial entry","date":{"dateval":[21,8,1862,false]},"citation_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"ef","gramps_id":"E3","type":"Marriage","date":{"dateval":[3,6,1859,false]},"citation_list":["c1"]}`)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s1","page":"p. 12, entry 34"}`)
	fake.SeedJSON(t, "notes", `{"handle":"todo-note","gramps_id":"N1","type":"To Do","text":{"string":"Find the 1862 burial\nsecond line"}}`)
	fake.SeedJSON(t, "notes", `{"handle":"research","gramps_id":"N2","type":"Research","text":{"string":"\nImported name annotations"}}`)
	fake.SeedJSON(t, "sources", `{"handle":"t1","gramps_id":"S2","title":"Find Walter's burial","tag_list":["todo"],"note_list":["todo-note"],"attribute_list":[{"type":"Status","value":"Open"},{"type":"Priority","value":"5"}]}`)
	fake.SeedJSON(t, "sources", `{"handle":"t2","gramps_id":"S3","title":"Finished","tag_list":["todo"],"note_list":["todo-note"],"attribute_list":[{"type":"Status","value":"Done"}]}`)
	fake.SeedJSON(t, "sources", `{"handle":"t3","gramps_id":"S4","title":"Check the date","tag_list":["todo"],"note_list":["todo-note"]}`)
	out, _, err := execute(t, "", append(base, "people", "review", "I1")...)
	if err != nil {
		t.Fatal(out, err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	review := resource.List(result["records"])[0]
	assertReviewedProfileEvidence(t, review)
	notes := resource.List(review["notes"])
	if len(notes) != 2 || notes[0].Str("text") != "Find the 1862 burial second line" || notes[1].Str("text") != "Imported name annotations" || notes[0]["truncated"] != false {
		t.Fatal("notes", notes)
	}
	tasks := resource.List(review.Obj("tasks")["records"])
	if len(tasks) != 2 || tasks[0].Str("gramps_id") != "S2" || tasks[1].Str("gramps_id") != "S4" {
		t.Fatal("tasks", tasks)
	}
	findings := review.Obj("findings")
	if findings.Obj("rule_counts").Str("person-name-marker") != "1" || !strings.Contains(out, `"path":"primary_name"`) || findings["inspected"] == nil || findings.Str("transaction") == "" {
		t.Fatal("findings", findings)
	}
	start := len(fake.Requests())
	text, _, err := execute(t, "I1 # reviewed person\n", append(base, "people", "review", "@-", "--audit=false", "--format", "text")...)
	if err != nil || strings.Contains(text, "Findings") || strings.Contains(text, `{"`) {
		t.Fatal("readable text review", text, err)
	}
	for _, want := range []string{"I1 Walter* Example", "1862-03-09", "Names (2)", "Birth Name (primary)", "Events (3)", "Exampleton", "Death — Burial entry", "1 (0 event, 1 participation)", "I2 Ezekiel Example (Birth)", "Open tasks (2)", "Find Walter's burial"} {
		if !strings.Contains(text, want) {
			t.Errorf("review lacks %q:\n%s", want, text)
		}
	}
	eventReads := 0
	for _, request := range fake.Requests()[start:] {
		if strings.HasPrefix(request.Path, "/api/events/") {
			eventReads++
		}
	}
	if eventReads != 1 {
		t.Fatal("review events were not read in one batch", fake.Requests()[start:])
	}
	commandText(t, base, []string{"people", "review", "I1", "I2", "--limit", "1"},
		"I1 Walter* Example", "Audit:", "Findings by rule", "person-name-marker", "1 of 2 records, incomplete", "--limit")
}

func assertReviewedProfileEvidence(t *testing.T, review resource.Object) {
	t.Helper()
	names := resource.List(review["names"])
	if len(names) != 2 || names[0]["primary"] != true || names[0].Str("citations") != "1" || names[0].Str("nickname") != "Walt" || names[1].Str("type") != "Also Known As" {
		t.Fatal("names", names)
	}
	events := resource.List(review["events"])
	if len(events) != 3 || events[0].Str("primary") != "birth" || events[0].Str("place") != "Exampleton" || events[0]["uncited"] != true || events[1]["uncited"] != false || events[1].Str("reference_citations") != "1" || events[2].Str("owner") != "F1" || review.Str("uncited_events") != "1" {
		t.Fatal("events", events)
	}
	family := resource.List(review["families"])[0]
	if family.Str("relation") != "parents" || family.Str("father") != "I2 Ezekiel Example" || family.Str("child_reference_citations") != "1" || family.Str("children") != "1" {
		t.Fatal("families", family)
	}
}
