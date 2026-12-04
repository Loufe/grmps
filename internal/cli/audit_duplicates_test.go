package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestAuditPlanDuplicatesUsesNativeMergeBudgetAndHash(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedDuplicateCitations(t, fake)
	path := filepath.Join(t.TempDir(), "audit.json")
	data := `{"records":[{"id":"sha256:a","rule":"citation-duplicate","records":[{"type":"citation","handle":"c10"},{"type":"citation","handle":"c2"},{"type":"citation","handle":"c1"}]}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, budget string
		changes      int
		deferred     int
	}{
		{"nested note merge does not fit", "8", 3, 1},
		{"full group fits including note and backlink changes", "9", 9, 0},
		{"even the cheapest pair exceeds the limit", "2", 0, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, _, err := execute(t, "", append(base, "audit", "plan-duplicates", "sha256:a", "--findings", "@"+path, "--max-record-changes", test.budget)...)
			var batch duplicateBatchResult
			if err != nil || jsoninput.Decode([]byte(out), &batch) != nil || batch.Survivor.GrampsID != "C1" || batch.GroupRecordChanges == nil || *batch.GroupRecordChanges != 9 || len(batch.Deferred) != test.deferred {
				t.Fatal(out, err)
			}
			if test.changes == 0 {
				if batch.Preview != nil || len(batch.MergeArgs) != 0 {
					t.Fatal("an oversized batch should have no preview", out)
				}
				return
			}
			if batch.Preview == nil || batch.Preview.RecordChanges != test.changes || !batch.Preview.CanApply {
				t.Fatal(out)
			}
			if test.deferred != 0 && (batch.Deferred[0].Record.GrampsID != "C2" || !strings.Contains(batch.Deferred[0].Reason, "budget")) {
				t.Fatal("expected to defer the costlier pair", out)
			}
			mergePreview := executeImport(t, base, append(batch.MergeArgs, "--dry-run")...)
			if mergePreview.Str("review_hash") != batch.Preview.ReviewHash {
				t.Fatal("emitted review hash does not bind the native preview", out, mergePreview)
			}
		})
	}
	changed := fake.Record(resource.Citations, "c2")
	changed["page"] = "entry 90"
	fake.Seed(t, "citations", changed)
	out, _, err := execute(t, "", append(base, "audit", "plan-duplicates", "sha256:a", "--findings", "@"+path)...)
	var batch duplicateBatchResult
	if err != nil || jsoninput.Decode([]byte(out), &batch) != nil || batch.Preview != nil || len(batch.Deferred) != 2 || !strings.Contains(batch.Deferred[0].Reason, "no longer has metadata equivalent") {
		t.Fatal("a changed group should be deferred", out, err)
	}
	if changed := mutations(fake.Requests()); len(changed) != 0 {
		t.Fatal(changed)
	}
}

func TestAuditPlanDuplicatesDefersInformationLoss(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	content := "A synthetic baptism register entry records the parish, the child, the child's parents, and the named witnesses."
	for i, body := range []string{content, content, "  " + content} {
		fake.SeedJSON(t, "notes", fmt.Sprintf(`{"handle":"n%d","gramps_id":"N%d","type":"Transcript","text":{"string":%q,"tags":[]},"tag_list":[]}`, i+1, i+1, body))
	}
	path := filepath.Join(t.TempDir(), "audit.json")
	data := `{"records":[{"id":"sha256:a","rule":"note-duplicate","records":[{"type":"note","handle":"n3"},{"type":"note","handle":"n1"},{"type":"note","handle":"n2"}]}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "", append(base, "audit", "plan-duplicates", "sha256:a", "--findings", "@"+path, "--survivor", "N2")...)
	var batch duplicateBatchResult
	if err != nil || jsoninput.Decode([]byte(out), &batch) != nil || batch.Preview == nil || batch.Survivor.GrampsID != "N2" || len(batch.Deferred) != 1 || batch.Deferred[0].Record.GrampsID != "N3" || batch.Deferred[0].Reason != "would discard text" {
		t.Fatal(out, err)
	}
	if changed := mutations(fake.Requests()); len(changed) != 0 {
		t.Fatal(changed)
	}
}
