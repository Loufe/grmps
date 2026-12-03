package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestReusedSharedSourceAndPlaceReceiveNoImportNotes(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"register","title":"Researched register title","note_list":[]}`)
	fake.SeedJSON(t, "places", `{"handle":"town","title":"Researched town title","placeref_list":[],"note_list":[]}`)
	branch, _ := importFixture(t, "CREATE TABLE IF NOT EXISTS SourceTemplateTable(TemplateID INTEGER PRIMARY KEY, Name TEXT, Description TEXT, Favorite INTEGER, Category TEXT, Footnote TEXT, ShortFootnote TEXT, Bibliography TEXT, FieldDefs BLOB); INSERT INTO SourceTemplateTable VALUES(10000,'Example template','Example description',0,'','[Title]','[Title]','[Title]',NULL); UPDATE SourceTable SET TemplateID=10000;")
	path := filepath.Join(t.TempDir(), "mapping.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	testcheck.Require(t).Error(err)
	reused := map[string]string{"source:20": "register", "place:8": "town"}
	for i := range mapping.Records {
		if handle := reused[mapping.Records[i].Source]; handle != "" {
			mapping.Records[i].Action, mapping.Records[i].Ref, mapping.Records[i].Snapshot, mapping.Records[i].SupportingChoice = "existing", handle, nil, ""
		}
	}
	testcheck.Require(t).Error(os.WriteFile(path, mustJSON(t, mapping), 0600))
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", path, "--output", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	for kind, handle := range map[resource.Type]string{resource.Sources: "register", resource.Places: "town"} {
		if notes, _ := fake.Record(kind, handle)["note_list"].([]any); len(notes) != 0 {
			t.Fatal("reused shared record received incoming label, field or template notes", kind, fake.Record(kind, handle))
		}
	}
}
