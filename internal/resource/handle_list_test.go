package resource

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestHandleListEditsPreserveOrderMetadataAndNoOps(t *testing.T) {
	var record Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"primary_name":{"citation_list":["c1","c1","c2"],"future":9007199254740993},"future":"keep"}`), &record))
	before, _ := Clone(record)
	if err := EditHandleList(record, "primary_name.citation_list", []string{"c1", "c3", "c3"}, []string{"c2"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(record.Obj("primary_name")["citation_list"], []any{"c1", "c1", "c3"}) || record.Obj("primary_name").Str("future") != "9007199254740993" || record.Str("future") != "keep" {
		t.Fatalf("list edits lost stored order, duplicates or metadata: %v", record)
	}
	stable, _ := Clone(record)
	if err := EditHandleList(record, "primary_name.citation_list", []string{"c3"}, []string{"absent"}); err != nil || !reflect.DeepEqual(stable, record) {
		t.Fatalf("idempotent edits changed the record: %v, %v", record, err)
	}
	if err := EditHandleList(record, "missing.citation_list", nil, []string{"c1"}); err != nil || !reflect.DeepEqual(stable, record) {
		t.Fatal("removal created an absent object")
	}
	if err := EditHandleList(record, "primary_name.citation_list", []string{"c1"}, []string{"c1"}); err == nil || !reflect.DeepEqual(stable, record) {
		t.Fatal("conflicting operations were allowed")
	}
	if reflect.DeepEqual(before, record) {
		t.Fatal("test did not exercise a list change")
	}
}

func TestHandleListPathsRequireSupportedSchemaFields(t *testing.T) {
	operations, err := ParseHandleListOperations(People, []string{"primary_name.citation_list=C1"}, nil)
	if err != nil || len(operations.Entries) != 1 || operations.Entries[0] != (HandleListOperation{Path: "primary_name.citation_list", Ref: "C1", Target: Citations}) {
		t.Fatalf("valid nested list rejected: %v, %v", operations, err)
	}
	for _, assignment := range []string{"citation_list", "citation_list=", "family_list=F1", "parent_family_list=F1", "event_ref_list=E1", "gender=C1", "primary_name.typo_list=C1", "typo.citation_list=C1", "alternate_names.0.citation_list=C1", "primary_name..citation_list=C1"} {
		if _, err := ParseHandleListOperations(People, []string{assignment}, nil); err == nil {
			t.Errorf("invalid list operation succeeded: %s", assignment)
		}
	}
}
