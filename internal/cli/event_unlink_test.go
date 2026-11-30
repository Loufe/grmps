package cli

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestEventDetachRemapsPrimaryIndexesAndPreservesEvidence(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "events", `{"handle":"e","gramps_id":"E1","type":"Birth","citation_list":["c"],"future":"evidence"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","birth_ref_index":1,"death_ref_index":2,"event_ref_list":[{"ref":"e","role":"Witness","future":1},{"ref":"e","role":"Primary","citation_list":["c"],"private":true},{"ref":"death","role":"Primary","future":9007199254740993}],"future":"keep"}`)
	fake.SeedJSON(t, "events", `{"handle":"death","gramps_id":"E2","type":"Death"}`)
	before, event := fake.Record(resource.People, "p"), fake.Record(resource.Events, "e")
	args := []string{"events", "detach", "E1", "--from", "person:I1", "--from", "person:p", "--role", "Witness"}
	review := executeImport(t, base, append(args, "--dry-run")...)
	if len(resource.List(review["steps"])) != 1 || len(mutations(fake.Requests())) != 0 {
		t.Fatal(review)
	}
	result := executeImport(t, base, args...)
	current := fake.Record(resource.People, "p")
	if result["verified"] != true || current.Str("birth_ref_index") != "0" || current.Str("death_ref_index") != "1" || current.Str("future") != "keep" || !reflect.DeepEqual(resource.List(before["event_ref_list"])[1:], resource.List(current["event_ref_list"])) || !reflect.DeepEqual(event, fake.Record(resource.Events, "e")) {
		t.Fatal("event evidence or primary mapping lost", current)
	}
	start := len(fake.Requests())
	result = executeImport(t, base, args...)
	if result.Str("outcome") != "unchanged" || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("repeat was not a no-op", result)
	}
	args = []string{"people", "detach-event", "I1", "--event", "E1"}
	if _, _, err := execute(t, "", append(base, args...)...); err == nil || !strings.Contains(err.Error(), "--clear-primary") {
		t.Fatal("implicit primary removal allowed", err)
	}
	result = executeImport(t, base, append(args, "--clear-primary")...)
	current = fake.Record(resource.People, "p")
	if current.Str("birth_ref_index") != "-1" || current.Str("death_ref_index") != "0" || len(resource.List(current["event_ref_list"])) != 1 || !reflect.DeepEqual(event, fake.Record(resource.Events, "e")) {
		t.Fatal(result, current)
	}
	retained := fake.Record(resource.People, "p")
	result = executeImport(t, base, "people", "clear-primary", "I1", "--primary", "both")
	if fake.Record(resource.People, "p").Str("death_ref_index") != "-1" || resource.List(fake.Record(resource.People, "p")["event_ref_list"])[0].Str("role") != "Unknown" || resource.List(retained["event_ref_list"])[0].Str("future") != resource.List(fake.Record(resource.People, "p")["event_ref_list"])[0].Str("future") {
		t.Fatal("clear deleted retained evidence", result)
	}
	start = len(fake.Requests())
	executeImport(t, base, "people", "clear-primary", "I1", "--primary", "both")
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("repeat clear wrote")
	}
}

func TestAttachPrimaryReselectsTheMainEventBeforeItsDuplicateIsDetached(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1"}`)
	fake.SeedJSON(t, "events", `{"handle":"a","gramps_id":"E1","type":"Death"}`)
	fake.SeedJSON(t, "events", `{"handle":"b","gramps_id":"E2","type":"Death"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","birth_ref_index":-1,"death_ref_index":0,"event_ref_list":[{"ref":"b","role":"Primary"},{"ref":"a","role":"Primary","citation_list":["c"]}]}`)
	if _, _, err := execute(t, "", append(base, "people", "detach-event", "I1", "--event", "E2")...); err == nil || !strings.Contains(err.Error(), "people attach-event --primary death") {
		t.Fatal("the refusal did not name the selection that keeps another death", err)
	}
	executeImport(t, base, "people", "attach-event", "I1", "--event", "E1", "--primary", "death")
	executeImport(t, base, "people", "detach-event", "I1", "--event", "E2")
	if person := fake.Record(resource.People, "p"); person.Str("death_ref_index") != "0" || fmt.Sprint(person["event_ref_list"]) != "[map[citation_list:[c] ref:a role:Primary]]" {
		t.Fatal("the alternate was not kept as the main death", person)
	}
	executeImport(t, base, "people", "clear-primary", "I1", "--primary", "death")
	executeImport(t, base, "people", "attach-event", "I1", "--event", "E1", "--primary", "death")
	if person := fake.Record(resource.People, "p"); person.Str("death_ref_index") != "0" || fmt.Sprint(person["event_ref_list"]) != "[map[citation_list:[c] ref:a role:Primary]]" {
		t.Fatal("selecting a demoted death added a reference instead of promoting it with its citations", person)
	}
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"a","role":"Unknown"},{"ref":"a","role":"Unknown","private":true}]}`)
	if _, _, err := execute(t, "", append(base, "people", "attach-event", "I1", "--event", "E1", "--primary", "death")...); err == nil || !strings.Contains(err.Error(), "people items I1 --list event_ref_list") {
		t.Fatal("two Unknown references were not refused with the route to remove one", err)
	}
}

func TestEventDetachPreflightsAllSubjectsAndRequiresExplicitAmbiguityResolution(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "events", `{"handle":"e","gramps_id":"E1","type":"Census"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","birth_ref_index":-1,"event_ref_list":[{"ref":"e","role":"Primary"}]}`)
	fake.SeedJSON(t, "families", `{"handle":"f","gramps_id":"F1","event_ref_list":[{"ref":"e","role":"Family","citation_list":["c"]}],"future":"keep"}`)
	for _, args := range [][]string{
		{"events", "detach", "E1", "--from", "person:I1", "--from", "person:missing"},
		{"events", "detach", "E1", "--from", "note:N1"},
		{"events", "detach", "E1", "--from", "person:I1", "--all-roles", "--role", "Primary"},
		{"people", "clear-primary", "I1", "--primary", "invalid"},
		{"people", "clear-primary", "I1"},
	} {
		if _, _, err := execute(t, "", append(base, args...)...); err == nil {
			t.Fatal("invalid options allowed", args)
		}
	}
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("invalid inputs wrote")
	}
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","birth_ref_index":-1,"event_ref_list":[{"ref":"e","role":"Primary","future":1},{"ref":"e","role":"Primary","future":2}]}`)
	if _, _, err := execute(t, "", append(base, "people", "detach-event", "I1", "--event", "E1")...); err == nil {
		t.Fatal("ambiguous role silently removed")
	}
	executeImport(t, base, "events", "detach", "E1", "--from", "person:I1", "--from", "family:F1", "--all-roles")
	if len(resource.List(fake.Record(resource.People, "p")["event_ref_list"])) != 0 || len(resource.List(fake.Record(resource.Families, "f")["event_ref_list"])) != 0 || fake.Record(resource.Families, "f").Str("future") != "keep" || fake.Record(resource.Events, "e") == nil {
		t.Fatal("all roles detach failed")
	}
}

func TestEventDetachFromSeveralSubjectsRespectsRecordLimit(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		cap    string
		reject bool
	}{{"1", true}, {"2", false}} {
		t.Run(test.cap, func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "events", `{"handle":"e","gramps_id":"E1","type":"Census"}`)
			fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":-1,"event_ref_list":[{"ref":"e","role":"Primary"}]}`)
			fake.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","birth_ref_index":-1,"event_ref_list":[{"ref":"e","role":"Primary"}]}`)
			out, _, err := execute(t, "", append(base, "events", "detach", "E1", "--from", "person:I1", "--from", "person:I2", "--max-record-changes", test.cap)...)
			writes := len(mutations(fake.Requests()))
			if test.reject {
				if err == nil || writes != 0 || !strings.Contains(err.Error(), "up to 2 records") {
					t.Fatal("oversized detach was not refused before any write", out, err, writes)
				}
				return
			}
			if err != nil || writes != 2 {
				t.Fatal("bounded detach failed", out, err, writes)
			}
		})
	}
}
