package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestImportFamilyReviewSelectsExplicitMembers(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"a","gramps_id":"I0001","primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example"}]},"parent_family_list":["family"],"attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`)
	fake.SeedJSON(t, "families", `{"handle":"family","gramps_id":"F0001","child_ref_list":[{"ref":"a"}]}`)
	db := rootsmagicfake.New(t)
	path := filepath.Join(t.TempDir(), "child.json")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "page.jpg"), []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	value := executeImport(t, base, "import", "family-review", db, "--media-root", root, "--family", "F0001", "--include-children", "--person", "person:1", "--output", path)
	members := resource.List(value["members"])
	if value.Str("source_family") != "family:5" || len(members) != 3 || len(resource.List(value["evidence"])) == 0 {
		t.Fatalf("unexpected family report: %v", value)
	}
	bundle, err := collection.LoadBundle(t.Context(), path)
	if err != nil || len(bundle.Media) != 2 || bundle.Media[0].SHA256 == "" || len(bundle.Selected) != 1 || bundle.Selected[0] != "person:1" || len(mutations(fake.Requests())) != 0 {
		t.Fatalf("family review must only save the selected local bundle: %v %v", bundle.Selected, err)
	}
}

func TestImportFamilyReviewRefusesConflictingAnchors(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"a","gramps_id":"I0001","attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"b","gramps_id":"I0002","attribute_list":[{"type":"Ancestry ID","value":"101:1030:200"}]}`)
	fake.SeedJSON(t, "families", `{"handle":"family","gramps_id":"F0001","father_handle":"b","child_ref_list":[{"ref":"a"}]}`)
	db := rootsmagicfake.New(t, `INSERT INTO PersonTable VALUES(4,0,'snapshot-uuid-4',''); INSERT INTO AncestryTable VALUES(2,0,4,'101:1030:200','200'); INSERT INTO FamilyTable VALUES(6,4,0,'');`)
	out, _, err := execute(t, "", append(base, "import", "family-review", db, "--family", "F0001")...)
	var report resource.Object
	if err == nil || jsoninput.Decode([]byte(out), &report) != nil {
		t.Fatalf("expected a conflict with a readable family report: %s %v", out, err)
	}
	if report.Str("source_family") != "" || len(resource.List(report["anchors"])) != 2 || len(mutations(fake.Requests())) != 0 {
		t.Fatalf("conflicting anchors must be reported without choosing a family: %v", report)
	}
}
