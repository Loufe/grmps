package contract_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeAlternateNameDateReplacementContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	source := s.written(t, "", "sources", "create", "--title", "Synthetic name evidence")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "entry 12")
	note := s.written(t, "", "notes", "create", "--type", "Research", "--text", "Synthetic qualification of an alternate name.")
	person := s.written(t, "", "people", "create", "--given", "Preferred", "--alternate-name", "Blank|Surname", "--alternate-name", "Dated|Surname")
	before := s.stored(t, resource.People, person.Str("handle"))
	names, _ := resource.Clone(resource.Object{"alternate_names": before["alternate_names"]})
	for i, name := range resource.List(names["alternate_names"]) {
		date := name.Obj("date")
		if _, ok := date["format"]; !ok {
			t.Fatal("native blank name date lacks the regression's response field", date)
		}
		delete(date, "format")
		delete(date, "year")
		name["first_name"] = name.Str("first_name") + " corrected"
		name["citation_list"], name["note_list"] = []any{citation.Str("handle")}, []any{note.Str("handle")}
		if i == 1 {
			qualified, err := dates.ParseDate("estimated between 1890 and 1892")
			if err != nil {
				t.Fatal(err)
			}
			name["date"] = qualified
		}
	}
	request, err := resource.Encode(resource.Object{"operations": []planmodel.Operation{{Type: "person", Ref: person.Str("handle"), Input: names}}})
	if err != nil {
		t.Fatal(err)
	}
	plan := filepath.Join(t.TempDir(), "name-plan.json")
	s.command(t, string(request), "reconcile", "prepare", "--input", "@-", "--output", plan)
	if !reflect.DeepEqual(before, s.stored(t, resource.People, person.Str("handle"))) {
		t.Fatal("name replacement preparation changed native data")
	}
	s.command(t, "", "reconcile", "apply", plan)
	after := s.stored(t, resource.People, person.Str("handle"))
	assertMutationPreservedFields(t, before, after, "alternate_names", "change")
	got := resource.List(after["alternate_names"])
	if len(got) != 2 || dates.DateText(got[0].Obj("date")) != "" || dates.DateText(got[1].Obj("date")) != "estimated between 1890 and 1892" {
		t.Fatal("native name date precision/qualification changed", got)
	}
	for i, name := range got {
		want := resource.List(names["alternate_names"])[i]
		if name.Str("first_name") != want.Str("first_name") || !reflect.DeepEqual(name["citation_list"], want["citation_list"]) || !reflect.DeepEqual(name["note_list"], want["note_list"]) {
			t.Fatal("name replacement lost evidence or chosen text", name, want)
		}
	}
}

func TestNativeContainingDateRangesKeepPartialEndpoints(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	for _, input := range []string{"between 1900-12 and 1900", "from 2000-02-29 to 2000-02", "between 5784-13-29 and 5784 (Hebrew)", "between 1900-00-31 and 1901-00-30"} {
		event := s.command(t, "", "events", "create", "--type", "Residence", "--date", input, "--result", "record")
		date := s.stored(t, resource.Events, event.Str("handle")).Obj("date")
		if dates.DateText(date) != input {
			t.Fatal("native server changed containing range precision", input, date)
		}
	}
}
