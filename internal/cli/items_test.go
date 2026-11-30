package cli

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestItemSelectorsSurviveReorderingAndPreserveEvidence(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria"},"alternate_names":[{"_class":"Name","first_name":"Mary","surname_list":[{"surname":"Sample","primary":true,"prefix":"de"}],"citation_list":[],"note_list":["n1"],"private":true,"future":9007199254740993},{"_class":"Name","first_name":"Marie","surname_list":[]}],"future":"keep"}`)
	out, _, err := execute(t, "", append(base, "people", "items", "I1", "--list", "alternate_names")...)
	if err != nil {
		t.Fatal(err)
	}
	var view resource.Object
	if err := jsoninput.Decode([]byte(out), &view); err != nil {
		t.Fatal(err)
	}
	selector := resource.List(view["records"])[0].Str("selector")
	assertViewText(t, base, []string{"people", "items", "I1", "--list", "alternate_names"},
		[]string{"person I1", "alternate names (2)", "Mary de Sample", "Marie", selector, "Unique"})
	record := server.Record(resource.People, "p1")
	names := record["alternate_names"].([]any)
	names[0], names[1] = names[1], names[0]
	server.Seed(t, "people", record)
	out, _, err = execute(t, "", append(base, "people", "edit-item", "I1", "--list", "alternate_names", "--select", selector, "--set", "first_name=Mary Ann", "--add", "citation_list=C1", "--result", "record")...)
	var stored resource.Object
	if decodeErr := jsoninput.Decode([]byte(out), &stored); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if stored.Str("handle") != "p1" {
		t.Fatal("record selection did not return primary native record", stored)
	}
	if err != nil || !strings.Contains(out, `9007199254740993`) || !strings.Contains(out, `"citation_list":["c1"]`) || !strings.Contains(out, `"note_list":["n1"]`) || !strings.Contains(out, `"prefix":"de"`) {
		t.Fatalf("item edit dropped metadata: %s %v", out, err)
	}
	names = server.Record(resource.People, "p1")["alternate_names"].([]any)
	if resource.Object(names[0].(map[string]any)).Str("first_name") != "Marie" || resource.Object(names[1].(map[string]any)).Str("first_name") != "Mary Ann" {
		t.Fatal("selector followed array index", names)
	}
	start := len(server.Requests())
	if _, _, err = execute(t, "", append(base, "people", "edit-item", "I1", "--list", "alternate_names", "--select", selector, "--set", "first_name=Stale")...); err == nil || !strings.Contains(err.Error(), "stale") || len(mutations(server.Requests()[start:])) > 0 {
		t.Fatal("stale selector sent write", err)
	}
}

func TestItemSelectorsRejectDuplicatesAndProtectedLists(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria"},"alternate_names":[{"first_name":"Mary"},{"first_name":"Mary"}]}`)
	item := resource.List(server.Record(resource.People, "p1")["alternate_names"])[0]
	selector, err := resource.ItemSelector(item)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = execute(t, "", append(base, "people", "edit-item", "I1", "--list", "alternate_names", "--select", selector, "--delete")...); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatal("identical duplicate guessed", err)
	}
	if len(mutations(server.Requests())) > 0 {
		t.Fatal("ambiguous item wrote")
	}
	start := len(server.Requests())
	for _, list := range []string{"child_ref_list", "father_handle", "future"} {
		if _, _, err = execute(t, "", append(base, "families", "edit-item", "F1", "--list", list, "--select", selector, "--delete")...); err == nil {
			t.Fatal("protected or unknown path accepted", list)
		}
	}
	if len(server.Requests()) != start {
		t.Fatal("invalid item path contacted server")
	}
}
