package cli

import (
	"fmt"
	"testing"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/resource"
)

func TestAuditBirthParentageUsesSelectedChildsPrimaryEvidence(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","parent_family_list":["f","adoptive","cited","absent"],"event_ref_list":[{"ref":"b","role":"Primary","citation_list":["c"]},{"ref":"b","role":"Primary","citation_list":["c"]},{"ref":"w","role":"Witness"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"b","gramps_id":"E1","type":"Baptism"}`)
	fake.SeedJSON(t, "events", `{"handle":"w","gramps_id":"E2","type":"Birth","citation_list":["other"]}`)
	fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1"}`)
	fake.SeedJSON(t, "citations", `{"handle":"other","gramps_id":"C2"}`)
	fake.SeedJSON(t, "families", `{"handle":"f","gramps_id":"F1","father_handle":"father","mother_handle":"mother","citation_list":["other"],"child_ref_list":[{"ref":"p","frel":"Birth","mrel":"Adopted"},{"ref":"sibling","frel":"Birth"}]}`)
	fake.SeedJSON(t, "families", `{"handle":"adoptive","father_handle":"dad","child_ref_list":[{"ref":"p","frel":"Adopted"}]}`)
	fake.SeedJSON(t, "families", `{"handle":"cited","father_handle":"father","child_ref_list":[{"ref":"p","frel":"Birth","citation_list":["c"]}]}`)
	fake.SeedJSON(t, "families", `{"handle":"absent","child_ref_list":[{"ref":"p","frel":"Birth"}]}`)
	args := []string{"audit", "run", "--subject", "person:I1", "--rule", "person-parentage-uncited"}
	out, _, err := execute(t, "", append(base, args...)...)
	if err != nil {
		t.Fatal(out, err)
	}
	findings, err := audit.DecodeRunFindings([]byte(out))
	if err != nil || len(findings) != 1 {
		t.Fatal(out, err)
	}
	f := findings[0]
	if len(f.Records) != 2 || f.Records[0].GrampsID != "F1" || f.Records[1].GrampsID != "I1" || f.Details["father_birth_link"] != true || f.Details["mother_birth_link"] != false || f.Details.Str("family_citation_count") != "1" {
		t.Fatal(f)
	}
	events, citations := resource.List(f.Details["events"]), resource.List(f.Details["citations"])
	if len(events) != 1 || events[0].Str("gramps_id") != "E1" || len(citations) != 1 || citations[0].Str("gramps_id") != "C1" {
		t.Fatal(f)
	}
	// Compare warm runs so only the first invocation pays for server discovery.
	before := len(fake.Requests())
	commandText(t, base, []string{"audit", "run", "--subject", "person:I1", "--rule", "event-uncited"}, "event-uncited")
	after := len(fake.Requests())
	commandText(t, base, append(args, "--rule", "residence-overlap"), "event E1", "citation C1")
	if len(fake.Requests())-after != after-before {
		t.Fatal("profile evidence checks changed scope read count", fake.Requests())
	}
}

func TestAuditResidenceOverlapKeepsEvidenceGroupsSeparate(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","event_ref_list":[{"ref":"a","role":"Primary"},{"ref":"a","role":"Primary"},{"ref":"b","role":"Primary","citation_list":["c1","c2"]},{"ref":"c","role":"Primary"},{"ref":"w","role":"Witness"},{"ref":"other","role":"Primary"},{"ref":"approx","role":"Primary"},{"ref":"text","role":"Primary"}]}`)
	for i := 1; i <= 3; i++ {
		fake.SeedJSON(t, "citations", fmt.Sprintf(`{"handle":"c%d","gramps_id":"C%d"}`, i, i))
	}
	const year = `{"dateval":[0,0,1870,false]}`
	for _, row := range []struct{ handle, place, citations, date string }{
		{"a", "v", `["c1","c2"]`, year},
		{"b", "v", `["c3"]`, year},
		{"c", "v", `["c3"]`, year},
		{"w", "v", `["c1"]`, year},
		{"other", "elsewhere", `["c1"]`, year},
		{"approx", "v", `["c1"]`, `{"modifier":3,"dateval":[0,0,1870,false]}`},
		{"text", "v", `["c1"]`, `{"modifier":6,"text":"1870"}`},
	} {
		fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":%q,"type":"Residence","description":%q,"place":%q,"date":%s,"citation_list":%s}`, row.handle, row.handle, row.place, row.date, row.citations))
	}
	args := []string{"audit", "run", "--subject", "person:I1", "--rule", "residence-overlap"}
	out, _, err := execute(t, "", append(base, args...)...)
	if err != nil {
		t.Fatal(out, err)
	}
	findings, err := audit.DecodeRunFindings([]byte(out))
	if err != nil || len(findings) != 2 {
		t.Fatal(out, err)
	}
	want := map[string]int{"ab": 2, "bc": 1}
	for _, f := range findings {
		if len(f.Records) != 3 || f.Records[2].GrampsID != "I1" || f.Details["merge_previews"] != nil {
			t.Fatal(f)
		}
		pair := f.Records[0].Handle + f.Records[1].Handle
		if want[pair] == 0 || len(resource.List(f.Details["citations"])) != want[pair] {
			t.Fatal(f)
		}
		delete(want, pair)
	}
}
