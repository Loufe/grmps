package cli

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeWorkflowReadsDoNotQueryIDs(t *testing.T) {
	t.Parallel()
	for _, workflow := range []string{"delete", "task", "family", "reconciliation"} {
		t.Run(workflow, func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
			fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","type":"To Do","text":{"string":"Old","tags":[]}}`)
			fake.SeedJSON(t, "sources", `{"handle":"task","gramps_id":"S1","title":"Task","tag_list":["todo"],"note_list":["n"],"attribute_list":[]}`)
			fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","note_list":["n"],"family_list":["f"]}`)
			fake.SeedJSON(t, "families", `{"handle":"f","gramps_id":"F1","father_handle":"p","mother_handle":"","child_ref_list":[]}`)
			args := []string{}
			input := ""
			switch workflow {
			case "delete":
				fake.SeedJSON(t, "sources", `{"handle":"source","gramps_id":"S2","title":"Source"}`)
				fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1","source_handle":"source"}`)
				// A record ID resembling the real backlink handle must not redirect it.
				fake.SeedJSON(t, "citations", `{"handle":"wrong","gramps_id":"c","source_handle":"unrelated"}`)
				args = []string{"sources", "delete", "handle:source", "--dry-run"}
			case "task":
				args = []string{"tasks", "edit", "handle:task", "--text", "New", "--subject", "person:handle:p", "--dry-run"}
			case "family":
				args = []string{"families", "set-parent", "handle:f", "--father", "", "--dry-run"}
			case "reconciliation":
				input = `{"operations":[{"type":"family","ref":"handle:f","family":{"father":""}}]}`
				args = []string{"reconcile", "prepare", "--input", "@-", "--output", filepath.Join(t.TempDir(), "plan.json")}
			}
			out, _, err := execute(t, input, append(base, args...)...)
			if err != nil {
				t.Fatal(out, err)
			}
			for _, request := range fake.Requests() {
				if request.Query.Has("gramps_id") {
					t.Fatalf("known native link searched IDs: %s %v", request.Path, request.Query)
				}
			}
			if workflow == "delete" {
				var preview resource.Object
				if jsoninput.Decode([]byte(out), &preview) != nil || len(resource.List(preview["incoming"])) != 1 || resource.List(preview["incoming"])[0].Str("handle") != "c" {
					t.Fatal("backlink was not inspected", out)
				}
			}
		})
	}
}
