package audit

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestAuditRepeatedEventsRetainsCompleteClaimsAndParticipation(t *testing.T) {
	for _, kind := range []resource.Type{resource.People, resource.Families} {
		for _, difference := range []string{"none", "date", "place", "type", "description", "evidence", "unknown claim", "role", "reference evidence", "privacy", "unknown reference", "same handle", "different profiles"} {
			t.Run(kind.Name+"/"+difference, func(t *testing.T) {
				d := newAuditData()
				first := resource.Object{"handle": "e1", "gramps_id": "E1", "type": "Birth", "date": map[string]any{"dateval": []any{1, 1, 1900, false}}, "place": "place", "description": "Claim", "citation_list": []any{"c"}, "note_list": []any{}, "private": false, "future": "retain"}
				second, _ := resource.Clone(first)
				second["handle"], second["gramps_id"] = "e2", "E2"
				ref := resource.Object{"ref": "e1", "role": "Primary", "citation_list": []any{}, "private": false, "future": "qualifier"}
				other, _ := resource.Clone(ref)
				other["ref"] = "e2"
				switch difference {
				case "date":
					second["date"] = map[string]any{"dateval": []any{1, 1, 1901, false}}
				case "place", "type", "description":
					second[difference] = "different"
				case "evidence":
					second["citation_list"] = []any{"different"}
				case "unknown claim":
					second["future"] = "different"
				case "role":
					other["role"] = "Witness"
				case "reference evidence":
					other["citation_list"] = []any{"different"}
				case "privacy":
					other["private"] = true
				case "unknown reference":
					other["future"] = "different"
				case "same handle":
					other["ref"] = "e1"
				}
				owner := resource.Object{"handle": "owner", "gramps_id": "owner-id", "event_ref_list": []any{map[string]any(ref), map[string]any(other)}}
				if difference == "different profiles" {
					owner["event_ref_list"] = []any{map[string]any(ref)}
					d.add(kind, resource.Object{"handle": "unrelated", "event_ref_list": []any{map[string]any(other)}}, true)
				}
				d.add(kind, owner, true)
				d.add(resource.Events, first, true)
				d.add(resource.Events, second, true)
				before, _ := resource.Encode(d.records)
				result := auditReport(t, d, "event-duplicate")
				after, _ := resource.Encode(d.records)
				if string(before) != string(after) {
					t.Fatal("audit changed native evidence")
				}
				findings := resource.List(result["records"])
				if difference != "none" {
					if len(findings) != 0 {
						t.Fatal("distinct claims or participation collapsed", result)
					}
					return
				}
				if len(findings) != 1 || len(resource.List(findings[0]["records"])) != 3 || findings[0].Obj("details")["survivor_requires_review"] != true || findings[0].Str("kind") != "review" {
					t.Fatal("candidate lost profile/evidence review scope", result)
				}
				preview := findings[0].Obj("details")["merge_previews"].([]any)[0].([]any)
				if !reflect.DeepEqual(preview, []any{"events", "merge", "handle:e1", "handle:e2", "--dry-run"}) {
					t.Fatal("candidate lacks guarded merge preview", preview)
				}
				id := findings[0].Str("id")
				owner["event_ref_list"] = []any{map[string]any(other), map[string]any(ref)}
				if resource.List(auditReport(t, d, "event-duplicate")["records"])[0].Str("id") != id {
					t.Fatal("candidate identity depends on event order")
				}
			})
		}
	}
}

func TestAuditRepeatedEventsDistinguishesParticipationGroups(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Events, `{"handle":"e1","type":"Marriage"}`)
	auditSeed(t, d, resource.Events, `{"handle":"e2","type":"Marriage"}`)
	auditSeed(t, d, resource.People, `{"handle":"p","event_ref_list":[{"ref":"e1","role":"Primary"},{"ref":"e2","role":"Primary"},{"ref":"e1","role":"Witness"},{"ref":"e2","role":"Witness"}]}`)
	findings := resource.List(auditReport(t, d, "event-duplicate")["records"])
	if len(findings) != 2 || findings[0].Str("id") == findings[1].Str("id") {
		t.Fatal("distinct participation candidates share a finding ID", findings)
	}
}

func TestAuditRepeatedVitalsSeparateSplitCopiesFromConflicts(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Events, `{"handle":"b1","gramps_id":"E1","type":"Birth","date":{"dateval":[22,5,1994,false]},"place":"","citation_list":["c"]}`)
	auditSeed(t, d, resource.Events, `{"handle":"b2","gramps_id":"E2","type":"Birth","date":{"dateval":[22,5,1994,false]},"place":"london","citation_list":[]}`)
	auditSeed(t, d, resource.Events, `{"handle":"d1","gramps_id":"E3","type":"Death","date":{"dateval":[0,0,1901,false]},"citation_list":[]}`)
	auditSeed(t, d, resource.Events, `{"handle":"d2","gramps_id":"E4","type":"Death","date":{"dateval":[0,0,1905,false]},"citation_list":["c"]}`)
	auditSeed(t, d, resource.Events, `{"handle":"w","gramps_id":"E5","type":"Birth","date":{"dateval":[1,1,2000,false]},"citation_list":[]}`)
	auditSeed(t, d, resource.Events, `{"handle":"r","gramps_id":"E6","type":"Residence","citation_list":[]}`)
	auditSeed(t, d, resource.Events, `{"handle":"r2","gramps_id":"E7","type":"Residence","citation_list":[]}`)
	auditSeed(t, d, resource.People, `{"handle":"p","gramps_id":"I1","birth_ref_index":1,"death_ref_index":2,"event_ref_list":[{"ref":"b1","role":"Primary"},{"ref":"b2","role":"Primary"},{"ref":"d1","role":"Primary"},{"ref":"d2","role":"Primary"},{"ref":"w","role":"Witness"},{"ref":"r","role":"Primary"},{"ref":"r2","role":"Primary"},{"ref":"b1","role":"Primary"}]}`)
	findings := resource.List(auditReport(t, d, "event-vital-repeated")["records"])
	if len(findings) != 2 {
		t.Fatal("expected one birth and one death candidate", findings)
	}
	byType := map[string]resource.Object{}
	for _, finding := range findings {
		byType[finding.Obj("details").Str("type")] = finding
	}
	birth, death := byType["Birth"].Obj("details"), byType["Death"].Obj("details")
	if birth["dates_agree"] != true || birth["complementary"] != true || len(resource.List(birth["events"])) != 2 || len(resource.List(byType["Birth"]["records"])) != 3 {
		t.Fatal("split birth copies not marked complementary or witness/repeated references counted", birth)
	}
	preview := birth["merge_previews"].([]any)[0].([]any)
	if !reflect.DeepEqual(preview, []any{"events", "merge", "handle:b2", "handle:b1", "--dry-run"}) {
		t.Fatal("selected birth does not lead the merge preview", preview)
	}
	if death["dates_agree"] != false || death["complementary"] != false {
		t.Fatal("conflicting death dates marked as copies", death)
	}
	if preview := death["merge_previews"].([]any)[0].([]any); preview[2] != "handle:d1" {
		t.Fatal("selected death does not lead the merge preview", preview)
	}
}
