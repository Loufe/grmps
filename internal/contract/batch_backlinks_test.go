package contract_test

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestBatchBacklinksContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	sources := []resource.Object{}
	for _, title := range []string{"Register", "Newspaper", "Certificate"} {
		sources = append(sources, s.written(t, "", "sources", "create", "--title", title))
	}
	s.command(t, "", "citations", "create", "--source", sources[0].Str("handle"), "--page", "42")
	for _, id := range []string{"handle", "gramps_id"} {
		refs := []string{sources[0].Str(id), sources[1].Str(id), sources[2].Str(id), sources[0].Str(id)}
		args := append([]string{"sources", "get"}, refs...)
		result := s.command(t, "", append(args, "--backlinks", "--keys", "title")...)
		records := resource.List(result["records"])
		if result["complete"] != true || len(records) != len(refs) {
			t.Fatal("batch backlink envelope lost completeness", result)
		}
		for i, ref := range refs {
			individual := s.command(t, "", "sources", "get", ref, "--backlinks")
			if records[i].Obj("backlinks") == nil || !reflect.DeepEqual(records[i]["backlinks"], individual["backlinks"]) {
				t.Fatal("batch backlinks differ from authoritative individual read", records[i], individual)
			}
		}
		limited := s.command(t, "", append(args, "--backlinks", "--limit", "1", "--keys", "title")...)
		if limited["complete"] != false || limited.Str("total") != "4" || len(resource.List(limited["records"])) != 1 || !reflect.DeepEqual(resource.List(limited["records"])[0]["backlinks"], records[0]["backlinks"]) {
			t.Fatal("bounded native batch lost backlinks or completeness", limited)
		}
	}
}
