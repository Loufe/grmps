package contract_test

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativePeopleReviewReadOnlyContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Synthetic parent")
	other := s.written(t, "", "people", "create", "--given", "Synthetic child")
	source := s.written(t, "", "sources", "create", "--title", "Synthetic register")
	first := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "entry 1")
	second := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "entry 2")
	census := s.written(t, "", "events", "create", "--type", "Census", "--date", "1901", "--to", "person:"+person.Str("handle"), "--role", "Witness")
	birth := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1880", "--set", `citation_list=["`+first.Str("handle")+`"]`, "--to", "person:"+person.Str("handle"), "--primary", "birth")
	s.command(t, "", "people", "attach-event", person.Str("handle"), "--event", birth.Str("handle"), "--role", "Witness")
	s.command(t, "", "people", "edit", person.Str("handle"), "--link-replace", `event_ref_list={"match":{"ref":"`+birth.Str("handle")+`","role":"Primary"},"value":{"private":true,"citation_list":["`+first.Str("handle")+`","`+second.Str("handle")+`"]}}`)
	s.command(t, "", "families", "create", "--father", person.Str("handle"), "--child", other.Str("handle"))
	otherDeath := s.written(t, "", "events", "create", "--type", "Death", "--date", "1950", "--to", "person:"+other.Str("handle"), "--primary", "death")
	task := s.written(t, "", "tasks", "create", "Retrieve synthetic birth", "--text", "Find the original birth entry", "--subject", "person:"+person.Str("handle"))
	s.command(t, "", "tasks", "create", "Retrieve synthetic death", "--text", "Find the child's death entry", "--subject", "person:"+other.Str("handle"))
	done := s.written(t, "", "tasks", "create", "Finished synthetic task", "--text", "Finished", "--subject", "person:"+person.Str("handle"))
	s.command(t, "", "tasks", "edit", done.Str("handle"), "--status", "Done")
	s.command(t, "", "notes", "create", "--type", "Research", "--text", strings.Repeat("é", 400), "--to", "person:"+person.Str("handle"))
	before, err := resource.FingerprintTree(t.Context(), s.client)
	if err != nil {
		t.Fatal(err)
	}
	review := s.command(t, "", "people", "review", person.Str("gramps_id"), person.Str("handle"))
	profiles := resource.List(review["records"])
	if review.Str("count") != "2" || review["complete"] != true || review["scope_complete"] != true || len(profiles) != 2 || profiles[1].Str("handle") != person.Str("handle") {
		t.Fatal("native ID/handle selection or metadata lost", review)
	}
	profile := profiles[0]
	assertReviewedNativeEvents(t, profile, census.Str("handle"), birth.Str("handle"))
	open := profile.Obj("tasks")
	if open.Str("total") != "1" || open["complete"] != true || resource.List(open["records"])[0].Str("handle") != task.Str("handle") {
		t.Fatal("native task subject or Done filtering failed", open)
	}
	audit := profile.Obj("findings")
	if audit.Obj("inspected").Str("people") != "1" || audit.Obj("inspected").Str("families") != "1" || audit["scope_complete"] != true {
		t.Fatal("native review recursively inspected relatives", audit)
	}
	encoded, err := resource.Encode(audit)
	if err != nil || strings.Contains(string(encoded), otherDeath.Str("handle")) {
		t.Fatal("relative event leaked into scoped findings", audit, err)
	}
	truncated := false
	for _, note := range resource.List(profile["notes"]) {
		truncated = truncated || note["truncated"] == true
	}
	if !truncated {
		t.Fatal("native note truncation was hidden", profile)
	}
	listed := s.command(t, "", "tasks", "list", "--subject", "person:"+person.Str("handle"), "--all")
	shown := s.command(t, "", "tasks", "show", task.Str("handle"))
	read := s.command(t, "", "people", "get", person.Str("handle"), other.Str("handle"))
	if listed.Str("total") != "1" || listed["complete"] != true || len(resource.List(shown["descriptions"])) != 1 || read.Str("count") != "2" || read["complete"] != true {
		t.Fatal("existing native task/read workflows changed", listed, shown, read)
	}
	after, err := resource.FingerprintTree(t.Context(), s.client)
	if err != nil || before.SHA256 != after.SHA256 || before.Transaction != after.Transaction || review.Str("transaction") != before.Transaction {
		t.Fatal("profile review or associated reads mutated the native tree", before, after, err)
	}
}

func assertReviewedNativeEvents(t *testing.T, profile resource.Object, census, birth string) {
	t.Helper()
	events := resource.List(profile["events"])
	if len(events) != 3 || events[0].Str("handle") != census || events[1].Str("handle") != birth || events[1].Str("primary") != "birth" || events[1].Str("citation_count") != "2" || events[1].Str("citations") != "1" || events[1].Str("reference_citations") != "2" || events[1].Obj("reference")["private"] != true || events[2].Str("role") != "Witness" {
		t.Fatal("native reference order, roles or overlapping evidence changed", profile)
	}
}
