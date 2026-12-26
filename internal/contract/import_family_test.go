package contract_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestReviewedFamilyReuseContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	people := map[string]string{}
	for index, given := range []string{"Alice", "Pat", "Jo"} {
		person := s.written(t, "", "people", "create", "--given", given, "--surname", "Example")
		s.command(t, "", "people", "edit", person.Str("handle"), "--external-id", fmt.Sprintf("ancestry:%d:1030:200", 100+index))
		people[given] = person.Str("handle")
	}
	family := s.written(t, "", "families", "create", "--father", people["Pat"], "--mother", people["Jo"], "--child", people["Alice"], "--father-relation", "Adopted", "--mother-relation", "Stepchild", "--relationship", "Unmarried")
	before := s.stored(t, resource.Families, family.Str("handle"))
	db := rootsmagicfake.New(t, `UPDATE ChildTable SET RelMother=0; INSERT INTO AncestryTable VALUES(2,0,2,'101:1030:200','200'),(3,0,3,'102:1030:200','200');`)
	root := t.TempDir()
	for _, folder := range []string{"scans", "other"} {
		if err := os.Mkdir(filepath.Join(root, folder), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, folder, "page.jpg"), []byte("native family evidence"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	branch := filepath.Join(t.TempDir(), "branch.json")
	s.command(t, "", "collection", "extract", db, "--person", "person:1", "--ancestors", "1", "--media-root", root, "--output", branch)
	path := filepath.Join(t.TempDir(), "mapping.json")
	s.command(t, "", "import", "match", branch, "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for i := range mapping.Records {
		record := &mapping.Records[i]
		if record.Kind == "family" {
			found = true
			if record.Action != "unresolved" || len(record.FamilyCandidates) != 1 || record.FamilyCandidates[0].Handle != family.Str("handle") {
				t.Fatal("native family not offered for review", record)
			}
			record.Action, record.Ref = "existing", family.Str("handle")
		}
	}
	if !found {
		t.Fatal("source family missing")
	}
	data, _ := json.Marshal(mapping)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	plan := filepath.Join(t.TempDir(), "plan.json")
	s.command(t, "", "import", "prepare", branch, "--mapping", path, "--output", plan)
	s.command(t, "", "reconcile", "apply", plan)
	after := s.stored(t, resource.Families, family.Str("handle"))
	if after.Str("type") != "Unmarried" || !reflect.DeepEqual(before["child_ref_list"], after["child_ref_list"]) {
		t.Fatal("family reuse changed native parentage metadata", before, after)
	}
	counts := s.command(t, "", "families", "list", "--all")
	if counts.Str("count") != "1" {
		t.Fatal("reviewed import created duplicate family", counts)
	}
}
