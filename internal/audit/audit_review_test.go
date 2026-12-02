package audit

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func auditFindings(result resource.Object, rule string) []resource.Object {
	found := []resource.Object{}
	for _, finding := range resource.List(result["records"]) {
		if finding.Str("rule") == rule {
			found = append(found, finding)
		}
	}
	return found
}

func TestAuditNamesCheckAlternatesAndEmbeddedVariants(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.People, `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Edith J.*","surname_list":[{"surname":"Sample"}]},"alternate_names":[{"first_name":"Edie*","surname_list":[{"surname":"Sample"}]},{"first_name":"Edith","surname_list":[{"surname":"Sample"}]}]}`)
	auditSeed(t, d, resource.People, `{"handle":"p2","gramps_id":"I2","primary_name":{"first_name":"Eleanor \"Nell\"","surname_list":[{"surname":"Example"}]},"alternate_names":[{"first_name":"Ellen","surname_list":[{"surname":"Carter (Karter)"}]}]}`)
	auditSeed(t, d, resource.People, `{"handle":"p3","gramps_id":"I3","primary_name":{"first_name":"Sean","surname_list":[{"surname":"O'Example"}]}}`)
	auditSeed(t, d, resource.People, `{"handle":"p4","gramps_id":"I4","primary_name":{"first_name":"Walter +","surname_list":[{"surname":"Example"}]},"alternate_names":[{"first_name":"+Walter"},{"first_name":"Walter","surname_list":[{"surname":"Example+"}]},{"first_name":"Walter","call":"Walt†"},{"first_name":"* Walter"},{"first_name":"Walter","surname_list":[{"prefix":"+de","surname":"Example"}]},{"first_name":"Walter","suffix":"✞"}]}`)
	auditSeed(t, d, resource.People, `{"handle":"p5","gramps_id":"I5","primary_name":{"first_name":"J.","surname_list":[{"surname":"Smith-Jones"}]}}`)
	result := auditReport(t, d, "person-name-marker", "person-name-embedded")
	markers := map[string]resource.Object{}
	for _, finding := range auditFindings(result, "person-name-marker") {
		record := resource.List(finding["records"])[0]
		markers[record.Str("gramps_id")+" "+record.Str("path")] = finding.Obj("details").Obj("fields")
		if record.Str("path") != "primary_name" && !strings.HasPrefix(finding.Obj("details").Str("selector"), "sha256:") {
			t.Fatal("alternate finding lacks an item selector", finding)
		}
	}
	want := map[string]resource.Object{
		"I1 primary_name": {"first_name": "Edith J.*"}, "I1 alternate_names[0]": {"first_name": "Edie*"},
		"I4 primary_name": {"first_name": "Walter +"}, "I4 alternate_names[0]": {"first_name": "+Walter"},
		"I4 alternate_names[1]": {"surname_list[0].surname": "Example+"}, "I4 alternate_names[2]": {"call": "Walt†"},
		"I4 alternate_names[3]": {"first_name": "* Walter"}, "I4 alternate_names[4]": {"surname_list[0].prefix": "+de"}, "I4 alternate_names[5]": {"suffix": "✞"},
	}
	if len(markers) != len(want) {
		t.Fatalf("a marker was missed or another name flagged: %#v", markers)
	}
	for key, fields := range want {
		for field, value := range fields {
			if len(markers[key]) != 1 || markers[key].Str(field) != value {
				t.Fatal(key, markers[key])
			}
		}
	}
	embedded := auditFindings(result, "person-name-embedded")
	if len(embedded) != 2 {
		t.Fatalf("apostrophes were flagged or quotes/parentheses missed: %#v", embedded)
	}
	fields := map[string]string{}
	for _, finding := range embedded {
		for key, value := range finding.Obj("details").Obj("fields") {
			fields[key] = (resource.Object{"value": value}).Str("value")
		}
	}
	if fields["first_name"] != `Eleanor "Nell"` || fields["surname_list[0].surname"] != "Carter (Karter)" {
		t.Fatal(fields)
	}
}

func TestAuditImportDateNotesCompareOwnerDates(t *testing.T) {
	d := newAuditData()
	notes := map[string]string{
		"n1":  "Original date: D.+18620821..+00000000..",
		"n2":  "Original date: D.+18620000..+00000000..",
		"n3":  "Original date: DA+18620000..+00000000..",
		"n4":  "Original date: D.+18620821..+00000000..\nBaptised the next day.",
		"n5":  "Original date: ABT 1862",
		"n6":  "Original date: 21 AUG 1862",
		"n7":  "Original date: 21 AUG 1862",
		"n8":  "Original date: 21 AUG 1862",
		"n9":  `Original date: <dateval val="1862-08-21"/>`,
		"n10": "Original date: TO 1850",
		"n11": "Original date: Tsome time in 1862",
	}
	for handle, text := range notes {
		body, err := json.Marshal(resource.Object{"handle": handle, "gramps_id": strings.ToUpper(handle), "type": "General", "text": resource.Object{"string": text, "tags": []any{}}})
		if err != nil {
			t.Fatal(err)
		}
		auditSeed(t, d, resource.Notes, string(body))
	}
	auditSeed(t, d, resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Death","date":{"calendar":0,"modifier":0,"quality":0,"dateval":[21,8,1862,false]},"note_list":["n1","n6","n8","n9","n11"],"attribute_list":[{"type":"Cause","value":"Fever","note_list":["n7"]}]}`)
	auditSeed(t, d, resource.Events, `{"handle":"e2","gramps_id":"E2","type":"Birth","date":{"calendar":0,"modifier":0,"quality":0,"dateval":[9,3,1862,false]},"note_list":["n2","n3","n4"]}`)
	auditSeed(t, d, resource.Events, `{"handle":"e3","gramps_id":"E3","type":"Residence","date":{"calendar":0,"modifier":3,"quality":0,"dateval":[0,0,1862,false]},"note_list":["n5"]}`)
	auditSeed(t, d, resource.Events, `{"handle":"e4","gramps_id":"E4","type":"Residence","date":{"calendar":0,"modifier":8,"quality":0,"dateval":[0,0,1850,false]},"note_list":["n10"]}`)
	auditSeed(t, d, resource.People, `{"handle":"p1","gramps_id":"I1","note_list":["n8"]}`)
	result := auditReport(t, d, "note-import-date")
	relations := map[string]string{}
	for _, finding := range auditFindings(result, "note-import-date") {
		relations[resource.List(finding["records"])[0].Str("gramps_id")] = finding.Obj("details").Str("relation")
	}
	want := map[string]string{
		"N1": "duplicates_owner_date", "N2": "differs_from_owner_date", "N3": "differs_from_owner_date",
		"N5": "duplicates_owner_date", "N6": "duplicates_owner_date", "N7": "other_owner", "N8": "other_owner",
		"N9": "not_plain_date", "N10": "duplicates_owner_date", "N11": "not_plain_date",
	}
	if len(relations) != len(want) {
		t.Fatalf("a note with more than the date was flagged, or a date missed: %#v", relations)
	}
	for id, relation := range want {
		if relations[id] != relation {
			t.Fatalf("%s: got %q want %q", id, relations[id], relation)
		}
	}
}

func TestAuditNoteTypeVariantsAndLabels(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Notes, `{"handle":"n1","gramps_id":"N1","type":"Source Text","text":{"string":"Register row.\nSecond line","tags":[]}}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n2","gramps_id":"N2","type":"Source text","text":{"string":"Another row","tags":[]}}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n3","gramps_id":"N3","type":"Source  Text","text":{"string":"Smith &amp; Sons ledger.\nSecond line","tags":[]}}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n4","gramps_id":"N4","type":"Research","text":{"string":"VERIFICATION (2 Jan 2026, A. Example): identity reasoning follows.","tags":[]}}`)
	result := auditReport(t, d, "note-type-variant", "note-html-entities")
	variants := auditFindings(result, "note-type-variant")
	if len(variants) != 1 || variants[0].Obj("details").Obj("counts").Str("Source text") != "1" || len(variants[0].Obj("details").Obj("counts")) != 3 {
		t.Fatalf("type variants not grouped: %#v", variants)
	}
	entities := auditFindings(result, "note-html-entities")
	if len(entities) != 1 || resource.List(entities[0]["records"])[0].Str("gramps_id") != "N3" {
		t.Fatalf("entity note missed or another note flagged: %#v", entities)
	}
	if label := resource.List(entities[0]["records"])[0].Str("label"); label != "Smith &amp; Sons ledger. Second line" {
		t.Fatal("note label", label)
	}
}

func TestAuditTranscriptionAcceptsInspectionDeclarations(t *testing.T) {
	for text, want := range map[string]string{
		"Relevant row transcription\nSaved original visually inspected, entry 80 only.": "declared_checked",
		"Original register independently inspected; row 4 transcribed.":                 "declared_checked",
		"Original not yet inspected; transcription from the index.":                     "unverified_text",
		"Obtain the original; it must be visually inspected before transcription.":      "unverified_text",
	} {
		d := newAuditData()
		auditSeed(t, d, resource.Media, `{"handle":"m","gramps_id":"O1","mime":"image/jpeg","desc":"Register","note_list":["n"]}`)
		auditSeed(t, d, resource.Notes, `{"handle":"n","gramps_id":"N1","type":"Source text","text":{"string":"`+strings.ReplaceAll(text, "\n", `\n`)+`","tags":[]}}`)
		if got := auditReport(t, d, "media-transcription-review").Obj("transcription_coverage"); got.Str(want) != "1" {
			t.Fatalf("%q: %v", text, got)
		}
	}
}

func TestAuditAcceptanceHidesUnchangedAndReopensEditedFindings(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Birth","citation_list":[]}`)
	auditSeed(t, d, resource.Events, `{"handle":"e2","gramps_id":"E2","type":"Death","citation_list":[]}`)
	result := auditReport(t, d, "event-uncited")
	ids := []string{}
	for _, finding := range resource.List(result["records"]) {
		ids = append(ids, finding.Str("id"))
	}
	options := AuditOptions{All: true, Rules: []string{"event-uncited"}}
	file, summary, err := AcceptAuditFindings(AuditAcceptance{}, auditRecheck(t, d, options, ids[0]), "Deliberately retained claim")
	if err != nil || len(file.Accepted) != 1 || len(summary.Added) != 1 {
		t.Fatal(file, summary, err)
	}
	if _, _, err := AcceptAuditFindings(file, auditRecheck(t, d, options, "sha256:"+strings.Repeat("0", 64)), "x"); err == nil {
		t.Fatal("accepted a finding absent from the fresh result")
	}
	if _, _, err := AcceptAuditFindings(file, auditRecheck(t, d, options, ids[0]), " "); err == nil {
		t.Fatal("accepted without a reason")
	}
	data, err := file.Encode()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseAuditAcceptance(data)
	if err != nil || len(parsed.Accepted) != 1 || parsed.Accepted[0].Records[0].RecordHash == "" {
		t.Fatal(string(data), err)
	}
	report := func(show bool) resource.Object {
		typed, _, err := d.report(AuditOptions{All: true, Rules: []string{"event-uncited"}, Accepted: &parsed, ShowAccepted: show})
		if err != nil {
			t.Fatal(err)
		}
		out, err := resource.ObjectOf(typed)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	hidden := report(false)
	if hidden.Str("total") != "1" || hidden.Obj("acceptance").Str("accepted") != "1" || hidden.Obj("acceptance").Obj("accepted_rule_counts").Str("event-uncited") != "1" {
		t.Fatal(hidden)
	}
	shown := report(true)
	if shown.Str("total") != "2" || !strings.Contains(string(mustEncode(t, shown)), `"status":"accepted"`) {
		t.Fatal(shown)
	}
	acceptedHandle := parsed.Accepted[0].Records[0].Handle
	d.get(resource.Events, acceptedHandle)["description"] = "edited"
	reopened := report(false)
	if reopened.Str("total") != "2" || reopened.Obj("acceptance").Str("reopened") != "1" || !strings.Contains(string(mustEncode(t, reopened)), `"status":"reopened"`) {
		t.Fatal("an edited record stayed accepted", reopened)
	}
	for _, bad := range []string{`{"accepted":[{"id":"x","rule":"r","records":[],"reason":"y"}]}`, `{"accepted":[],"extra":1}`, `{"accepted":[{"id":"` + ids[0] + `","rule":"r","records":[],"reason":""}]}`} {
		if _, err := ParseAuditAcceptance([]byte(bad)); err == nil {
			t.Fatal("accepted invalid file", bad)
		}
	}
}

func mustEncode(t *testing.T, value any) []byte {
	t.Helper()
	data, err := resource.Encode(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Two known Ancestry collection citation strings are generic locators: the
// audit flags them and never groups their citations as duplicates, unlike a
// specific entry.
func TestAuditGenericAncestryLocatorsAreNeverDuplicates(t *testing.T) {
	source := `{"handle":"s1","gramps_id":"S1","title":"Synthetic register collection","author":"Clerk","note_list":[]}`
	for page, generic := range map[string]bool{
		"RootsWeb; Ontario, Canada; Wesleyan Methodist Baptismal Register":                                    true,
		"Institut Généalogique Drouin; Montreal, Quebec, Canada; Drouin Collection; Author: Example Compiler": true,
		"Entry 4": false,
	} {
		t.Run(page, func(t *testing.T) {
			citations := []resource.Object{}
			d, lookup := newAuditData(), resource.NewLookup(nil)
			for _, handle := range []string{"c1", "c2"} {
				body := `{"handle":"` + handle + `","gramps_id":"` + strings.ToUpper(handle) + `","page":"` + page + `","source_handle":"s1","note_list":[]}`
				auditSeed(t, d, resource.Citations, body)
				citations = append(citations, d.get(resource.Citations, handle))
			}
			auditSeed(t, d, resource.Sources, source)
			if err := lookup.Remember(resource.Sources, d.get(resource.Sources, "s1")); err != nil {
				t.Fatal(err)
			}
			result := auditReport(t, d, string(RuleCitationLocatorGeneric), string(RuleCitationDuplicate))
			flagged := auditFindings(result, string(RuleCitationLocatorGeneric))
			if generic && (len(flagged) != 2 || flagged[0].Obj("details").Str("page") != page) || !generic && len(flagged) != 0 {
				t.Fatalf("generic locator misclassified: %#v", flagged)
			}
			if duplicates := auditFindings(result, string(RuleCitationDuplicate)); generic == (len(duplicates) != 0) {
				t.Fatalf("duplicate grouping: %#v", duplicates)
			}
			keys, err := DuplicateKeys(t.Context(), lookup, resource.Citations, citations)
			if err != nil {
				t.Fatal(err)
			}
			if len(keys) != 2 || generic != (keys[0] == "") || keys[0] != keys[1] {
				t.Fatal("duplicate identities", keys)
			}
		})
	}
}
