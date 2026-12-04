package contract_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeFamilySummaryContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	father := s.written(t, "", "people", "create", "--given", "Father")
	mother := s.written(t, "", "people", "create", "--given", "Mother")
	first := s.written(t, "", "people", "create", "--given", "First")
	second := s.written(t, "", "people", "create", "--given", "Second")
	source := s.written(t, "", "sources", "create", "--title", "Relationship evidence")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "12")
	note := s.written(t, "", "notes", "create", "--text", "Child relationship context")
	family := s.written(t, "", "families", "create", "--father", father.Str("handle"), "--mother", mother.Str("handle"),
		"--relationship", "Married", "--child", second.Str("handle"), "--child", first.Str("handle"),
		"--father-relation", "Adopted", "--child-citation", citation.Str("handle"), "--child-note", note.Str("handle"))
	s.command(t, "", "families", "replace-child", family.Str("handle"), second.Str("handle"), "--input", `{"private":true}`)
	stored := s.stored(t, resource.Families, family.Str("handle"))
	listed := s.command(t, "", "families", "list")
	for _, summary := range []resource.Object{resource.List(listed["records"])[0], resource.Families.Summary().Of(stored)} {
		if summary.Str("father_handle") != father.Str("handle") || summary.Str("mother_handle") != mother.Str("handle") || summary.Str("relationship") != "Married" || !reflect.DeepEqual(summary["child_references"], stored["child_ref_list"]) {
			t.Fatal("native family summary lost parent identity or complete child references", summary, stored)
		}
	}
	person := s.command(t, "", "people", "show", father.Str("handle"), "--sections", "families")
	summary := resource.List(person.Obj("families")["records"])[0]
	children := resource.List(summary["children"])
	assertNativeFamilyChildren(t, children, stored, second.Str("handle"), first.Str("handle"))
	if summary["child_references"] != nil {
		t.Fatal("native person family view lost child order or reference metadata", person)
	}
	place := s.written(t, "", "places", "create", "--title", "Marriage location")
	event := s.written(t, "", "events", "create", "--type", "Marriage", "--date", "1900", "--place", place.Str("handle"), "--to", "family:"+family.Str("handle"), "--role", "Family")
	s.command(t, "", "families", "edit", family.Str("handle"), "--link-replace", `event_ref_list={"match":{"ref":"`+event.Str("handle")+`"},"value":{"private":true,"attribute_list":[{"type":"Context","value":"Native event reference"}]}}`,
		"--set", `citation_list=["`+citation.Str("handle")+`"]`, "--set", `note_list=["`+note.Str("handle")+`"]`, "--set", `attribute_list=[{"type":"Context","value":"Native family attribute"}]`)
	image := filepath.Join(t.TempDir(), "family.png")
	writeOCRFixture(t, image)
	s.command(t, "", "media", "upload", image, "--to", "family:"+family.Str("handle"))
	stored = s.stored(t, resource.Families, family.Str("handle"))
	view := s.command(t, "", "families", "show", family.Str("handle"))
	children = resource.List(view.Obj("children")["records"])
	assertNativeFamilyChildren(t, children, stored, second.Str("handle"), first.Str("handle"))
	if resource.List(children[0]["evidence"])[0].Str("page") != "12" || resource.List(children[0]["notes"])[0].Str("text") != "Child relationship context" {
		t.Fatal("expanded native family lost child relationship evidence", view)
	}
	events := resource.List(view.Obj("events")["records"])
	if len(events) != 1 || !reflect.DeepEqual(events[0].Obj("reference"), resource.List(stored["event_ref_list"])[0]) || events[0].Obj("event").Obj("place").Str("name") != "Marriage location" {
		t.Fatal("expanded native family lost complete event reference or location", view)
	}
	for section, count := range map[string]string{"parents": "2", "children": "2", "events": "1", "evidence": "1", "notes": "1", "media": "1", "attributes": "1"} {
		if status := view.Obj("section_status").Obj(section); status.Str("count") != count || status.Str("total") != count || status["complete"] != true {
			t.Fatal("native family section metadata lost", section, view)
		}
	}
	bounded := s.command(t, "", "families", "show", family.Str("handle"), family.Str("handle"), "--sections", "parents,children", "--linked-limit", "1")
	for _, view := range resource.List(bounded["records"]) {
		for _, section := range []string{"parents", "children"} {
			status := view.Obj("section_status").Obj(section)
			if status.Str("count") != "1" || status.Str("total") != "2" || status["complete"] != false || view["sections_complete"] != false {
				t.Fatal("native family limits hid truncation", bounded)
			}
		}
		if resource.List(view.Obj("children")["records"])[0].Obj("reference").Str("frel") != "Adopted" {
			t.Fatal("bounded native child relationship lost", bounded)
		}
	}
	if !reflect.DeepEqual(stored, s.stored(t, resource.Families, family.Str("handle"))) {
		t.Fatal("family research mutated the native family")
	}
	personBefore := s.stored(t, resource.People, first.Str("handle"))
	s.reviewedOrder(t, "families", "reorder-children", family.Str("handle"), first.Str("handle"), second.Str("handle"), "--max-record-changes", "1")
	beforeRefs := resource.List(stored["child_ref_list"])
	afterRefs := resource.List(s.stored(t, resource.Families, family.Str("handle"))["child_ref_list"])
	if !reflect.DeepEqual(afterRefs, []resource.Object{beforeRefs[1], beforeRefs[0]}) ||
		!reflect.DeepEqual(personBefore, s.stored(t, resource.People, first.Str("handle"))) {
		t.Fatal("native reorder changed child evidence or reciprocal membership", afterRefs)
	}
}

func assertNativeFamilyChildren(t *testing.T, children []resource.Object, stored resource.Object, first, second string) {
	t.Helper()
	if len(children) != 2 || children[0].Obj("person").Str("handle") != first || children[1].Obj("person").Str("handle") != second || !reflect.DeepEqual(children[0].Obj("reference"), resource.List(stored["child_ref_list"])[0]) {
		t.Fatal("native family lost ordered child references", children, stored)
	}
}
