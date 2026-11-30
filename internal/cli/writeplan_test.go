package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestTypedDryRunPreviewsEveryWriteAndKeepsExistingFields(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		args  []string
		steps int
	}{
		{"note", []string{"notes", "create", "--to", "person:I123456789012", "--text", "Keep this reasoning", "--dry-run"}, 2},
		{"task", []string{"tasks", "create", "Find baptism", "--subject", "person:I123456789012", "--text", "Check register", "--dry-run"}, 4},
		{"task update", []string{"tasks", "edit", "S1", "--status", "Done", "--dry-run"}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, base := recordServer(t)
			srv.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I123456789012","note_list":["existing"],"future":9007199254740993}`)
			srv.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","tag_list":["todo"],"title":"Original","future":9007199254740993,"attribute_list":[{"type":"Status","value":"Open","private":true},{"type":"Priority","value":"5"}]}`)
			if tc.name == "task update" {
				srv.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
			}
			t.Cleanup(func() {
				if writes := mutations(srv.Requests()); len(writes) != 0 {
					t.Errorf("preview sent writes: %v", requestCalls(writes))
				}
			})
			out, _, err := execute(t, "", append(base, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			var preview resource.Object
			if err := json.Unmarshal([]byte(out), &preview); err != nil {
				t.Fatal(err)
			}
			steps := resource.List(preview["steps"])
			if preview["dry_run"] != true || len(steps) != tc.steps {
				t.Fatalf("missing planned writes: %s", out)
			}
			if strings.Contains(out, "future") {
				t.Fatalf("unchanged fields cluttered the diff: %s", out)
			}
			if tc.name == "task update" {
				changes := resource.List(steps[0]["changes"])
				if len(changes) != 1 || changes[0]["field"] != "attribute_list" || !strings.Contains(out, `"value":"Done"`) || !strings.Contains(out, `"private":true`) {
					t.Fatalf("incorrect update diff: %s", out)
				}
				return
			}
			var noteHandle string
			for _, step := range steps {
				if step["type"] == "note" {
					noteHandle = step.Str("handle")
				}
			}
			link := steps[len(steps)-1]
			changes := resource.List(link["changes"])
			if link["target"] != "person:I123456789012" || len(changes) != 1 || changes[0]["field"] != "note_list" || fmt.Sprint(changes[0]["from"]) != "[existing]" || fmt.Sprint(changes[0]["to"]) != "[existing "+noteHandle+"]" {
				t.Fatalf("link preview lost an existing note or used a different planned handle: %s", out)
			}
		})
	}
}
