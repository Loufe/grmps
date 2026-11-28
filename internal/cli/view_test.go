package cli

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestSelectedSectionsAndEvidenceAvoidUnusedReads(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Maria","citation_list":["c"]},"event_ref_list":[{"ref":"unread-event","role":"Primary"}],"family_list":["unread-family"],"citation_list":["unread-general-citation"],"note_list":["unread-note"]}`)
	fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1","page":"42","source_handle":"unread-source"}`)
	result := executeImport(t, base, "people", "show", "I1", "--sections", "names", "--evidence", "citations", "--keys", "primary_name.name,primary_name.evidence.page")
	if result.Obj("primary_name").Str("name") != "Maria" || resource.List(result.Obj("primary_name")["evidence"])[0].Str("page") != "42" {
		t.Fatal(result)
	}
	for _, request := range fake.Requests() {
		if request.Path != "/api/people/" && request.Path != "/api/citations/" {
			t.Fatal("unselected data fetched", request)
		}
	}
}

func TestBoundedReadsAndNestedProjectionPreserveCompleteness(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, json := range []string{`{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"First"},"alternate_names":[{"first_name":"Alias","type":"Also Known As"}]}`, `{"handle":"p2","gramps_id":"I2","primary_name":{"first_name":"Second"}}`} {
		fake.SeedJSON(t, "people", json)
	}
	result := executeImport(t, base, "people", "list", "--all", "--limit", "1", "--keys", "primary_name.first_name,alternate_names.first_name")
	records := resource.List(result["records"])
	if len(records) != 1 || result["complete"] != false || result.Str("total") != "2" || records[0].Obj("primary_name").Str("first_name") == "" {
		t.Fatal(result)
	}
	result = executeImport(t, base, "people", "get", "I1", "missing-unread", "--limit", "1", "--keys", "alternate_names.first_name")
	records = resource.List(result["records"])
	if result["complete"] != false || result.Str("total") != "2" || resource.List(records[0]["alternate_names"])[0].Str("first_name") != "Alias" {
		t.Fatal(result)
	}
	result = executeImport(t, base, "people", "get", "I1", "--keys", "primary_name.first_name")
	if result.Obj("primary_name").Str("first_name") != "First" || len(result) != 1 {
		t.Fatal(result)
	}
}

func TestTimelineLimitExpandsOnlyReturnedEvidence(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Subject"},"event_ref_list":[{"ref":"late","role":"Primary"},{"ref":"early","role":"Primary"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"early","gramps_id":"E1","type":"Birth","date":{"dateval":[0,0,1880,false]},"citation_list":["c"]}`)
	fake.SeedJSON(t, "events", `{"handle":"late","gramps_id":"E2","type":"Death","date":{"dateval":[0,0,1950,false]},"citation_list":["unread-citation"],"place":"unread-place"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1","page":"42","source_handle":"unread-source"}`)
	result := executeImport(t, base, "people", "timeline", "I1", "--families=false", "--evidence", "citations", "--limit", "1", "--keys", "records.type,records.evidence.page")
	if result["complete"] != false || result.Str("total") != "2" || resource.List(result["records"])[0].Str("type") != "Birth" {
		t.Fatal(result)
	}
	for _, request := range fake.Requests() {
		if request.Path == "/api/places/" || request.Path == "/api/sources/" {
			t.Fatal("unreturned timeline evidence expanded", request)
		}
	}
}
