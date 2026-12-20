package cli

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestImportCoverageReview(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := rootsmagicfake.New(t, `INSERT INTO AncestryTable VALUES(2,0,2,'101:1030:200','200'),(3,0,3,'101:1030:200','200');`)
	result := executeImport(t, base, "import", "review", file, "--compare-live", "--details", "--root", "person:1", "--queued", "100:1030:200")
	rows := resource.List(result["records"])
	if len(rows) != 3 || result.Obj("counts").Str("conflict") != "2" || result.Obj("counts").Str("queued") != "1" || result.Obj("missing_relationships").Str("root") != "1" {
		t.Fatal(result)
	}
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("review changed the tree")
	}
}

func TestImportReviewQueueAndCandidates(t *testing.T) {
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"a","gramps_id":"I1","attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`)
	fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","text":{"string":"123456789012: parent, 123456789013: later addition"}}`)
	file := rootsmagicfake.New(t, `INSERT INTO AncestryTable VALUES(2,0,2,'123456789012:1030:200','200'),(3,0,3,'102:1030:200','200');`)
	result := executeImport(t, base, "import", "review", file, "--compare-live", "--root", "person:1", "--queue-note", "N1", "--ancestry-scope", "1030:200")
	counts := result.Obj("counts")
	if counts.Str("matched") != "1" || counts.Str("missing") != "2" || counts.Str("queued") != "1" || result.Obj("candidate_relationships").Str("ancestor") != "1" || result["records"] != nil {
		t.Fatal(result)
	}
	if absent, ok := result["queued_keys_absent_from_source"].([]any); !ok || len(absent) != 1 || absent[0] != "123456789013:1030:200" {
		t.Fatal(result)
	}
}

func TestImportReviewDuplicateOwnersAndPlaceholder(t *testing.T) {
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"a","gramps_id":"I1","attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"b","gramps_id":"I2","attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`)
	file := rootsmagicfake.New(t, `INSERT INTO AncestryTable VALUES(2,0,2,'101:1030:200','200'),(3,0,3,'102:1030:200','200');
 UPDATE NameTable SET Given='[Unknown]',Surname='[Unknown]' WHERE OwnerID=2;`)
	result := executeImport(t, base, "import", "review", file, "--compare-live", "--excluded", "person:3")
	counts := result.Obj("counts")
	if counts.Str("conflict") != "1" || counts.Str("missing") != "2" || counts.Str("previously_excluded") != "1" || counts.Str("possible_placeholder") != "1" || counts.Str("candidates") != "0" {
		t.Fatal(result)
	}
}
