package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestExpandedResearchViewsPreserveReferencesProvenanceAndBoundaries(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"person","gramps_id":"I1","primary_name":{"first_name":"Witness"},"event_ref_list":[{"ref":"event","role":"Witness","private":true,"citation_list":["citation"],"note_list":["role-note"],"unknown":9007199254740993},{"ref":"event","role":2}],"media_list":[{"ref":"media","rect":[10,20,30,40],"private":true,"citation_list":["citation"],"unknown":9007199254740993}]}`)
	fake.SeedJSON(t, "people", `{"handle":"second","gramps_id":"I2","primary_name":{"first_name":"Participant"},"event_ref_list":[{"ref":"event","role":{"value":1,"string":""}}]}`)
	fake.SeedJSON(t, "places", `{"handle":"town","gramps_id":"P1","title":"Town, County","name":{"value":"Town","lang":"en","date":{"dateval":[0,0,1880,false]}},"place_type":"Town","alt_names":[{"value":"Former Town","lang":"en","date":{"dateval":[0,0,1850,false]}}],"alt_loc":[{"city":"Town","parish":"Historic parish","county":"County","unknown":9007199254740993}],"urls":[{"path":"https://example.org/town","type":"Web Home","desc":"Gazetteer","private":true,"unknown":9007199254740993}],"lat":"43.1","long":"-79.1","placeref_list":[{"ref":"county","date":{"dateval":[0,0,1880,false]},"private":true,"unknown":9007199254740993}]}`)
	fake.SeedJSON(t, "places", `{"handle":"county","gramps_id":"P2","title":"County","placeref_list":[]}`)
	fake.SeedJSON(t, "repositories", `{"handle":"repository","gramps_id":"R1","name":"Archive","type":"Archive","address_list":[{"street":"1 Example Street","city":"Town","county":"County","date":{"dateval":[0,0,1880,false]}}]}`)
	fake.SeedJSON(t, "sources", `{"handle":"source","gramps_id":"S1","title":"Register","author":"Recorder","pubinfo":"Published 1850","attribute_list":[{"type":"Original URL","value":"https://example.org/register"}],"reporef_list":[{"ref":"repository","call_number":"A12","media_type":"Book","unknown":9007199254740993}]}`)
	fake.SeedJSON(t, "citations", `{"handle":"citation","gramps_id":"C1","page":"42","source_handle":"source","attribute_list":[{"type":"Original URL","value":"https://example.org/page/42"}],"media_list":[{"ref":"media","rect":[10,20,30,40],"unknown":9007199254740993}]}`)
	fake.SeedJSON(t, "notes", `{"handle":"note","gramps_id":"N1","type":"Event Note","text":{"string":"Evidence context"}}`)
	fake.SeedJSON(t, "notes", `{"handle":"role-note","gramps_id":"N2","type":"Event Note","text":{"string":"Witness participation note"}}`)
	fake.SeedJSON(t, "notes", `{"handle":"link-note","gramps_id":"N3","type":"Research","text":{"string":"See the birth","tags":[{"name":"link","value":"gramps://Event/handle/event","ranges":[[8,13]]}]}}`)
	fake.SeedJSON(t, "media", `{"handle":"media","gramps_id":"O1","desc":"Register page","checksum":"original-checksum","mime":"image/png","path":"original.png"}`)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Birth","date":{"dateval":[0,0,1880,false]},"place":"town","description":"Claim","citation_list":["citation"],"note_list":["note"],"media_list":[{"ref":"media","rect":[0,0,100,100],"citation_list":["citation"],"note_list":["note"],"unknown":9007199254740993}]}`)
	fake.SeedJSON(t, "tags", `{"handle":"tag","name":"Research","color":"#00ff00","priority":2}`)
	start := len(fake.Requests())
	event := executeImport(t, base, "events", "show", "E1")
	assertEventReferrers(t, event)
	mediaRefs := resource.List(event.Obj("media")["records"])
	if len(mediaRefs) != 1 || mediaRefs[0].Obj("reference").Str("unknown") != "9007199254740993" || len(resource.List(mediaRefs[0]["evidence"])) != 1 {
		t.Fatal("linked image reference evidence lost", event)
	}
	citation := executeImport(t, base, "citations", "show", "C1")
	if citation.Str("page") != "42" || citation.Obj("source").Str("author") != "Recorder" || resource.List(citation.Obj("source")["repositories"])[0].Obj("reference").Str("unknown") != "9007199254740993" {
		t.Fatal("citation provenance lost", citation)
	}
	media := executeImport(t, base, "media", "show", "O1", "--sections", "provenance", "--evidence", "repositories")
	if media.Obj("original").Str("checksum") != "original-checksum" || media.Obj("owners").Str("count") != "3" {
		t.Fatal("original/ownership context lost", media)
	}
	startPlace := len(fake.Requests())
	placeMetadata := executeImport(t, base, "places", "show", "P1", "--sections", "attributes", "--evidence", "none")
	urls := resource.List(placeMetadata["urls"])
	locations := resource.List(placeMetadata["alternate_locations"])
	if placeMetadata.Str("name") != "Town, County" || placeMetadata.Str("type") != "Town" || placeMetadata.Obj("local_name").Str("value") != "Town" || placeMetadata.Obj("local_name").Str("lang") != "en" {
		t.Fatal("native place type or local name lost", placeMetadata)
	}
	if len(urls) != 1 || urls[0].Str("path") != "https://example.org/town" || urls[0]["private"] != true || urls[0].Str("unknown") != "9007199254740993" || len(locations) != 1 || locations[0].Str("unknown") != "9007199254740993" {
		t.Fatal("place links or alternate location metadata lost", placeMetadata)
	}
	if len(fake.Requests()[startPlace:]) != 1 {
		t.Fatal("native place metadata fetched unrelated records", fake.Requests()[startPlace:])
	}
	place := executeImport(t, base, "places", "show", "P1", "--sections", "hierarchy", "--hierarchy-depth", "0")
	if place["sections_complete"] != false || place.Obj("section_status").Obj("hierarchy")["complete"] != false || !strings.Contains(string(mustJSON(t, place)), "county") {
		t.Fatal("hierarchy bound disappeared", place)
	}
	limited := executeImport(t, base, "events", "show", "E1", "--sections", "participants", "--linked-limit", "1")
	if limited["sections_complete"] != false || limited.Obj("section_status").Obj("participants").Str("total") != "2" {
		t.Fatal("owner bound disappeared", limited)
	}
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("research views wrote records")
	}
	assertExpandedResearchText(t, base)
}

// assertEventReferrers checks that an event's participants keep their reference
// metadata and are not listed again among its other referrers.
func assertEventReferrers(t *testing.T, event resource.Object) {
	t.Helper()
	participants := resource.List(event.Obj("participants")["records"])
	if len(participants) != 2 || participants[0].Obj("owner").Str("name") != "Witness" || resource.List(participants[0]["references"])[0].Obj("metadata").Str("unknown") != "9007199254740993" {
		t.Fatal("participants or reference metadata lost", event)
	}
	if referrers := resource.List(event.Obj("referenced_by")["records"]); len(referrers) != 1 || referrers[0].Obj("owner").Str("gramps_id") != "N3" {
		t.Fatal("participants were listed again as referrers", event)
	}
}

func assertExpandedResearchText(t *testing.T, base []string) {
	t.Helper()
	event := assertViewText(t, base, []string{"events", "show", "E1"}, []string{"E1 Birth 1880 Claim",
		"Participants (2)", "I2", "Primary", "Referenced by (1)", "N3", "Evidence context", "O1", "Links (2)", "https://example.org/page/42", "https://example.org/register"})
	if witness, note, clergy := strings.Index(event, "1. Witness"), strings.Index(event, "Witness participation note"), strings.Index(event, "2. Clergy"); witness < 0 || witness >= note || note >= clergy {
		t.Errorf("participation note is missing or belongs to the wrong role:\n%s", event)
	}
	if identity, _, _ := strings.Cut(event, "Place hierarchy"); strings.Count(identity, "1880") != 1 {
		t.Errorf("event date is not shown once:\n%s", identity)
	}
	for _, test := range []struct {
		args []string
		want []string
	}{
		{[]string{"places", "show", "P1"}, []string{"P1 Town, County", "Place hierarchy (2)", "P2 County", "1880", "43.1", "Alternate names (1)", "Former Town", "1850", "Alternate locations (1)", "Historic parish, Town, County", "https://example.org/town"}},
		{[]string{"places", "show", "P1", "--hierarchy-depth", "0"}, []string{"Place hierarchy (1)", "Incomplete: 1 unread beyond the hierarchy boundary", "--hierarchy-depth"}},
		{[]string{"citations", "show", "C1"}, []string{"C1 42", "S1 Register", "Repositories (1)", "A12", "https://example.org/page/42"}},
		{[]string{"sources", "show", "S1"}, []string{"S1 Register", "Recorder", "Published 1850", "Repositories (1)", "R1", "Archive", "A12", "Book", "Original URLs (1)", "https://example.org/register"}},
		{[]string{"repositories", "show", "R1"}, []string{"R1 Archive", "Type:", "Addresses (1)", "1 Example Street, Town, County", "1880"}},
		{[]string{"media", "show", "O1", "--sections", "provenance"}, []string{"O1 Register page", "original.png", "image/png", "Media owners (3)"}},
		{[]string{"tags", "show", "tag"}, []string{"Research", "#00ff00", "Priority:"}},
	} {
		assertViewText(t, base, test.args, test.want)
	}
}

// A place's hierarchy follows its parents up and its enclosed places down, so
// a town leaves out its sibling and the county holds both; an enclosed
// place's other parent, which no bound would walk, is listed apart from the
// boundary and leaves the hierarchy complete.
func TestPlaceHierarchyFollowsParentsUpAndEnclosedPlacesDown(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "places", `{"handle":"county","gramps_id":"P1","title":"County"}`)
	fake.SeedJSON(t, "places", `{"handle":"parish","gramps_id":"P2","title":"Parish"}`)
	fake.SeedJSON(t, "places", `{"handle":"town","gramps_id":"P3","title":"Town","placeref_list":[{"ref":"county"}]}`)
	fake.SeedJSON(t, "places", `{"handle":"village","gramps_id":"P4","title":"Village","placeref_list":[{"ref":"county"},{"ref":"parish"}]}`)
	for _, test := range []struct {
		root, nodes, others string
	}{{"P3", "P1,P3", ""}, {"P1", "P1,P3,P4", "parish"}} {
		result := executeImport(t, base, "places", "show", test.root, "--sections", "hierarchy")
		hierarchy := result.Obj("hierarchy")
		ids := []string{}
		for _, node := range resource.List(hierarchy["nodes"]) {
			ids = append(ids, node.Str("gramps_id"))
		}
		others := strings.Join(resource.HandleValues(hierarchy, "other_parents"), ",")
		if slices.Sort(ids); strings.Join(ids, ",") != test.nodes || others != test.others || len(resource.List(hierarchy["boundary"])) != 0 || hierarchy["complete"] != true || result["sections_complete"] != true {
			t.Fatal("place hierarchy crossed to a sibling, lost an enclosed place or counted an unwalked parent as unread", test.root, result)
		}
	}
	assertViewText(t, base, []string{"places", "show", "P1", "--sections", "hierarchy"}, []string{"Other parents of enclosed places, outside this hierarchy: 1."})
}

func TestResearchSectionsAvoidUnusedReadsAndRawViewBypassesExpansion(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","type":"Birth","place":"unread-place","citation_list":["unread-citation"],"note_list":["unread-note"],"media_list":[{"ref":"unread-media"}],"unknown":9007199254740993}`)
	fake.SeedJSON(t, "people", `{"handle":"person","gramps_id":"I1","primary_name":{"first_name":"Witness"},"event_ref_list":[{"ref":"event","role":"Witness"}]}`)
	result := executeImport(t, base, "events", "show", "E1", "--sections", "participants")
	if result.Obj("participants").Str("count") != "1" {
		t.Fatal("participant missing", result)
	}
	for _, request := range commandRequests(fake.Requests()) {
		if request.Path != "/api/events/" && request.Path != "/api/events/event" && request.Path != "/api/people/" {
			t.Fatal("unselected section fetched", request)
		}
	}
	start := len(fake.Requests())
	result = executeImport(t, base, "events", "show", "E1", "--result", "record")
	if result.Str("unknown") != "9007199254740993" || len(fake.Requests()[start:]) != 1 {
		t.Fatal("raw view expanded related records or lost native fields", result)
	}
}
