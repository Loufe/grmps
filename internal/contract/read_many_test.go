package contract_test

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestNativeManyReads(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	first := s.written(t, "", "people", "create", "--given", "First")
	second := s.written(t, "", "people", "create", "--given", "Second")
	third := s.written(t, "", "people", "create", "--given", "Third")
	byIDs := s.command(t, "", "people", "get", "id:"+third.Str("gramps_id"), first.Str("gramps_id"), second.Str("gramps_id"), "id:"+third.Str("gramps_id"))
	resolved := resource.List(byIDs["records"])
	if len(resolved) != 4 || resolved[0].Str("handle") != third.Str("handle") || resolved[1].Str("handle") != first.Str("handle") || resolved[2].Str("handle") != second.Str("handle") || resolved[3].Str("handle") != third.Str("handle") || resolved[0].Obj("primary_name").Str("first_name") != "Third" {
		t.Fatal("native exact ID query changed order or returned projected snapshots", byIDs)
	}
	result := s.command(t, "", "people", "get", second.Str("handle"), first.Str("handle"), second.Str("handle"))
	records := resource.List(result["records"])
	if len(records) != 3 || records[0].Str("handle") != second.Str("handle") || records[1].Str("handle") != first.Str("handle") || result["complete"] != true {
		t.Fatal(result)
	}
	shown := s.command(t, "", "people", "show", first.Str("handle"), second.Str("handle"))
	if len(resource.List(shown["records"])) != 2 {
		t.Fatal(shown)
	}
}

func TestNativeIdentifierNamespaceContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	first := s.written(t, "", "sources", "create", "--title", "Handle owner")
	second := s.written(t, "", "sources", "create", "--title", "ID owner")
	third := s.written(t, "", "sources", "create", "--title", "Third owner")
	// Native Gramps permits a custom ID with the same string as another
	// record's handle. Construct that fixture through the native write runtime.
	before := s.stored(t, resource.Sources, second.Str("handle"))
	after, err := resource.Clone(before)
	if err != nil {
		t.Fatal(err)
	}
	after["gramps_id"] = first.Str("handle")
	if _, err := testWriteRuntime(t, s.writer).Execute(t.Context(), []write.Step{{Type: resource.Sources, Before: before, After: after}}); err != nil {
		t.Fatal(err)
	}
	for _, refs := range [][]string{{"id:" + first.Str("handle"), "handle:" + first.Str("handle")}, {"handle:" + first.Str("handle"), "id:" + first.Str("handle")}} {
		refs = append(refs, "id:"+first.Str("gramps_id"), "id:"+third.Str("gramps_id"))
		result := s.command(t, "", append([]string{"sources", "get"}, refs...)...)
		for i, record := range resource.List(result["records"]) {
			want := "Handle owner"
			if refs[i] == "id:"+first.Str("handle") {
				want = "ID owner"
			} else if refs[i] == "id:"+third.Str("gramps_id") {
				want = "Third owner"
			}
			if record.Str("title") != want {
				t.Fatal("native multi-read confused ID and handle owners", refs, result)
			}
		}
	}
	if _, err := resource.Get(t.Context(), s.client, resource.Sources, "id:"+second.Str("handle"), nil); err == nil || !resource.IsNotFound(err) {
		t.Fatal("native explicit absent ID fell back to an existing handle", err)
	}
}
