package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestFamilyShowManyKeepsOrderedReferencesAndSharesEvidenceReads(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, person := range []string{
		`{"handle":"father","gramps_id":"I1","primary_name":{"first_name":"Father"}}`,
		`{"handle":"mother","gramps_id":"I2","primary_name":{"first_name":"Mother"}}`,
		`{"handle":"first","gramps_id":"I3","primary_name":{"first_name":"First"}}`,
		`{"handle":"second","gramps_id":"I4","primary_name":{"first_name":"Second"}}`,
	} {
		fake.SeedJSON(t, "people", person)
	}
	fake.SeedJSON(t, "sources", `{"handle":"source","gramps_id":"S1","title":"Register","reporef_list":[{"ref":"repository","call_number":"A12","media_type":"Book"}]}`)
	fake.SeedJSON(t, "repositories", `{"handle":"repository","gramps_id":"R1","name":"Archive"}`)
	fake.SeedJSON(t, "citations", `{"handle":"citation","gramps_id":"C1","source_handle":"source","page":"42"}`)
	fake.SeedJSON(t, "notes", `{"handle":"note","gramps_id":"N1","type":"Research","text":{"string":"Relationship context"}}`)
	fake.SeedJSON(t, "places", `{"handle":"place","gramps_id":"P1","title":"Town"}`)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Marriage","place":"place","date":{"dateval":[0,0,1900,false]},"citation_list":["citation"]}`)
	fake.SeedJSON(t, "media", `{"handle":"media","gramps_id":"O1","desc":"Record image"}`)
	family := `{"handle":"family","gramps_id":"F1","type":"Married","father_handle":"father","mother_handle":"mother","child_ref_list":[{"ref":"second","frel":"Adopted","mrel":"Birth","private":true,"citation_list":["citation"],"note_list":["note"],"future":9007199254740993},{"ref":"first","frel":"Birth","mrel":"Foster"},{"ref":"second","frel":"Foster","mrel":"Birth"}],"event_ref_list":[{"ref":"event","role":"Family","citation_list":["citation"],"note_list":["note"],"future":9007199254740993},{"ref":"event","role":"Witness"}],"citation_list":["citation"],"note_list":["note"],"media_list":[{"ref":"media","rect":[0,0,100,100],"future":9007199254740993}],"attribute_list":[{"type":"Context","value":"Retained","citation_list":["citation"],"future":9007199254740993}]} `
	fake.SeedJSON(t, "families", family)
	other, err := resource.DecodeMutationInput([]byte(family))
	if err != nil {
		t.Fatal(err)
	}
	other["handle"], other["gramps_id"] = "other", "F2"
	fake.Seed(t, "families", other)
	result := executeImport(t, base, "families", "show", "handle:other", "handle:family", "handle:other")
	views := resource.List(result["records"])
	if len(views) != 3 || views[0].Str("handle") != "other" || views[1].Str("handle") != "family" || views[2].Str("handle") != "other" || result["complete"] != true {
		t.Fatal("family view changed requested order", result)
	}
	view := views[1]
	children := resource.List(view.Obj("children")["records"])
	if len(children) != 3 || children[0].Obj("person").Str("name") != "Second" || children[1].Obj("person").Str("name") != "First" || children[2].Obj("reference").Str("frel") != "Foster" || !reflect.DeepEqual(children[0].Obj("reference"), resource.List(fake.Record(resource.Families, "family")["child_ref_list"])[0]) {
		t.Fatal("family child order, repeated targets or complete reference metadata lost", view)
	}
	if resource.List(children[0]["evidence"])[0].Obj("source").Str("title") != "Register" || resource.List(children[0]["notes"])[0].Str("text") != "Relationship context" {
		t.Fatal("child relationship evidence lost", children[0])
	}
	events := resource.List(view.Obj("events")["records"])
	if len(events) != 2 || events[0].Obj("reference").Str("future") != "9007199254740993" || events[1].Obj("reference").Str("role") != "Witness" || events[0].Obj("event").Obj("place").Str("name") != "Town" || view["sections_complete"] != true {
		t.Fatal("family event references or selected-section completeness lost", view)
	}
	if view.Obj("parents").Str("count") != "2" || view.Obj("attributes").Str("count") != "1" || view.Obj("media").Str("count") != "1" || view.Obj("evidence").Str("count") != "1" || view.Obj("notes").Str("count") != "1" {
		t.Fatal("family section counts lost", view)
	}
	batches := map[string]int{}
	for _, request := range commandRequests(fake.Requests()) {
		if request.Method != "GET" || !request.Query.Has("handles") {
			t.Fatal("family research scanned a collection or bypassed shared handle batches", request)
		}
		batches[request.Path]++
	}
	for kind, count := range batches {
		if count != 1 {
			t.Fatal("family views repeated shared linked reads", kind, count)
		}
	}
	assertViewText(t, base, []string{"families", "show", "F1", "--linked-limit", "2"},
		[]string{"F1 Married", "Parents (2)", "Children (2)", "I4", "Adopted", "Relationship context", "E1", "P1 Town", "Witness", "2 of 3 records, incomplete", "--linked-limit"})
}

func TestFamilyShowBoundsSelectedListsBeforeReadsAndPreservesTotals(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"child","gramps_id":"I1","primary_name":{"first_name":"Selected child"}}`)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Marriage"}`)
	fake.SeedJSON(t, "citations", `{"handle":"citation","gramps_id":"C1","source_handle":"unread-source"}`)
	fake.SeedJSON(t, "notes", `{"handle":"note","gramps_id":"N1","text":{"string":"Context"}}`)
	fake.SeedJSON(t, "media", `{"handle":"media","gramps_id":"O1","desc":"Image"}`)
	fake.SeedJSON(t, "families", `{"handle":"family","gramps_id":"F1","father_handle":"unread-father","mother_handle":"unread-mother","child_ref_list":[{"ref":"child","frel":"Adopted","mrel":"Birth","future":9007199254740993},{"ref":"unread-child"}],"event_ref_list":[{"ref":"event","role":"Family"},{"ref":"unread-event"}],"citation_list":["citation","unread-citation"],"note_list":["note","unread-note"],"media_list":[{"ref":"media"},{"ref":"unread-media"}],"attribute_list":[{"type":"Selected","value":"First"},{"type":"Unselected","value":"Second"}],"future":9007199254740993}`)
	view := executeImport(t, base, "families", "show", "handle:family", "--sections", "children,events,evidence,notes,media,attributes", "--linked-limit", "1", "--evidence", "citations")
	for _, section := range []string{"children", "events", "evidence", "notes", "media", "attributes"} {
		status := view.Obj("section_status").Obj(section)
		if status.Str("count") != "1" || status.Str("total") != "2" || status["complete"] != false {
			t.Fatal("a bounded family section lost its totals", section, view)
		}
	}
	if view["sections_complete"] != false || resource.List(view.Obj("children")["records"])[0].Obj("reference").Str("future") != "9007199254740993" {
		t.Fatal("bounded child metadata or overall completeness lost", view)
	}
	for _, request := range commandRequests(fake.Requests()) {
		if request.Method != "GET" || !request.Query.Has("handles") {
			t.Fatal("bounded view scanned a collection", request)
		}
		for _, handle := range strings.Split(request.Query.Get("handles"), ",") {
			if handle == "" {
				continue
			}
			if handle != "family" && handle != "child" && handle != "event" && handle != "citation" && handle != "note" && handle != "media" {
				t.Fatal("bounded family view read an unselected record", request)
			}
		}
	}
	start := len(fake.Requests())
	none := executeImport(t, base, "families", "show", "handle:family", "--sections", "evidence", "--evidence", "none")
	if status := none.Obj("section_status").Obj("evidence"); status.Str("count") != "0" || status.Str("total") != "2" || status["complete"] != false || len(fake.Requests()[start:]) != 1 {
		t.Fatal("disabled evidence expansion hid native totals or fetched evidence", none, fake.Requests()[start:])
	}
	start = len(fake.Requests())
	raw := executeImport(t, base, "families", "show", "handle:family", "--result", "record")
	if raw.Str("future") != "9007199254740993" || len(fake.Requests()[start:]) != 1 {
		t.Fatal("raw family view lost unknown data or expanded links", raw, fake.Requests()[start:])
	}
	text, _, err := execute(t, "", append(base, "families", "show", "handle:family", "--sections", "attributes", "--linked-limit", "1", "--format", "text")...)
	if err != nil || !strings.Contains(text, "Attributes (1):\n  Type      Value\n  Selected  First\n") ||
		!strings.Contains(text, "1 of 2 records, incomplete; Increase --linked-limit") {
		t.Fatalf("attribute section lost its text table: %v\n%s", err, text)
	}
}

func TestFamilyShowHandlesEmptyFamiliesAndBoundsParents(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "families", `{"handle":"empty","gramps_id":"F1"}`)
	view := executeImport(t, base, "families", "show", "handle:empty")
	if view["sections_complete"] != true || view.Obj("children").Str("total") != "0" {
		t.Fatal("empty family has invalid sections", view)
	}
	fake.SeedJSON(t, "people", `{"handle":"father","gramps_id":"I1","primary_name":{"first_name":"Father"}}`)
	fake.SeedJSON(t, "families", `{"handle":"parents","gramps_id":"F2","father_handle":"father","mother_handle":"unread-mother"}`)
	view = executeImport(t, base, "families", "show", "handle:parents", "--sections", "parents", "--linked-limit", "1")
	parents := resource.List(view.Obj("parents")["records"])
	if len(parents) != 1 || parents[0].Str("role") != "father" || parents[0].Obj("person").Str("name") != "Father" || view.Obj("parents").Str("total") != "2" || view["sections_complete"] != false || view.Str("mother_handle") != "unread-mother" {
		t.Fatal("parent bounds changed native parent identity", view)
	}
	start := len(fake.Requests())
	for _, flags := range [][]string{{"--sections", "families"}, {"--linked-limit", "-1"}} {
		if _, _, err := execute(t, "", append(append(base, "families", "show", "handle:parents"), flags...)...); err == nil || len(fake.Requests()) != start {
			t.Fatal("invalid family view contacted the server", flags, err)
		}
	}
}

func TestFamilyShowOmitsUnselectedEventNotesAndEvidence(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "notes", `{"handle":"note","gramps_id":"N1","type":"General","text":{"string":"Event context"}}`)
	fake.SeedJSON(t, "citations", `{"handle":"citation","gramps_id":"C1","page":"42"}`)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Marriage","date":{"dateval":[0,0,1900,false]},"citation_list":["citation"],"note_list":["note"]}`)
	fake.SeedJSON(t, "families", `{"handle":"family","gramps_id":"F1","event_ref_list":[{"ref":"event","role":"Family"}]}`)
	view := executeImport(t, base, "families", "show", "handle:family", "--sections", "events")
	event := resource.List(view.Obj("events")["records"])[0].Obj("event")
	if _, found := event["notes"]; found {
		t.Fatal("unread event notes appeared as an empty list", event)
	}
	if _, found := event["evidence"]; found || event["date_native"] != nil {
		t.Fatal("unselected event evidence or native dates appeared", event)
	}
	view = executeImport(t, base, "families", "show", "handle:family", "--sections", "events,notes,evidence", "--evidence", "citations", "--native-dates")
	event = resource.List(view.Obj("events")["records"])[0].Obj("event")
	if resource.List(event["notes"])[0].Str("gramps_id") != "N1" || resource.List(event["evidence"])[0].Str("page") != "42" || event.Obj("date_native") == nil {
		t.Fatal("selected event notes, evidence or native dates were lost", event)
	}
}
