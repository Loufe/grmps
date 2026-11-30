package contract_test

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestSearchIndexContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "IndexMarker")
	before := s.stored(t, resource.People, person.Str("handle"))
	status := s.command(t, "", "search-index", "status")
	if status.Obj("index")["count"] == nil {
		t.Fatal(status)
	}
	result := s.command(t, "", "search-index", "rebuild", "--full", "--wait")
	if result["complete"] != true || result["status_verified"] != true || result.Str("job_id") == "" {
		t.Fatal("native reindex job/result missing", result)
	}
	if !reflect.DeepEqual(before, s.stored(t, resource.People, person.Str("handle"))) {
		t.Fatal("reindex changed native person")
	}
	hits := s.command(t, "", "search", "IndexMarker")
	if hits.Str("count") != "1" {
		t.Fatal("reindexed native search cannot find fixture", hits)
	}
	observed := s.command(t, "", "search-index", "status", "--job", result.Str("job_id"))
	if observed.Obj("observed_job").Str("state") != "SUCCESS" {
		t.Fatal("status lost native job", observed)
	}
}
