package audit

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/golden"
)

type auditFixtureRecord struct {
	kind resource.Type
	body string
}

const auditFixtureText = "The inspected marriage entry identifies Anne as Robert's wife and names both parents. The exact birthday remains unproved."

// auditRuleFixtures holds, for every registered rule, synthetic records on
// which that rule alone reports a finding.
var auditRuleFixtures = map[RuleID][]auditFixtureRecord{
	RuleEventUncited:      {{resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Birth","place":"pl","citation_list":[]}`}},
	RuleEventPlaceEmpty:   {{resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Birth","place":"","citation_list":["c"]}`}},
	RuleEventDateYearList: {{resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Residence","date":{"modifier":6,"text":"1844 1847","sortval":0}}`}},
	RuleEventAgeConflict: {
		{resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Birth","date":{"dateval":[10,2,1870,false]}}`},
		{resource.Events, `{"handle":"e2","gramps_id":"E2","type":"Burial","date":{"dateval":[15,8,1939,false]}}`},
		{resource.People, `{"handle":"p1","gramps_id":"I1","birth_ref_index":0,"event_ref_list":[{"ref":"e1","role":"Primary"},{"ref":"e2","role":"Primary","attribute_list":[{"type":"Age","value":"64"}]}]}`},
	},
	RulePersonEvidenceEmpty:      {{resource.People, `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Anna"},"event_ref_list":[]}`}},
	RulePersonNameMarker:         {{resource.People, `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Anna*"}}`}},
	RulePersonNameEmbedded:       {{resource.People, `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Anna (Nan)"}}`}},
	RulePersonAlternateRedundant: {{resource.People, `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Anna","nick":"Nan"},"alternate_names":[{"first_name":"Anna","nick":""}]}`}},
	RuleCitationLocatorEmpty:     {{resource.Citations, `{"handle":"c1","gramps_id":"C1","page":""}`}},
	RuleCitationLocatorGeneric: {
		{resource.Sources, `{"handle":"s1","gramps_id":"S1","title":"Parish register"}`},
		{resource.Citations, `{"handle":"c1","gramps_id":"C1","page":"Parish register","source_handle":"s1"}`},
	},
	RuleCitationImageReference:   {{resource.Citations, `{"handle":"c1","gramps_id":"C1","page":"https://example.org/register/scan.jpg","media_list":[]}`}},
	RuleMediaTitleEmpty:          {{resource.Media, `{"handle":"m1","gramps_id":"O1","mime":"text/plain","desc":""}`}},
	RuleMediaMetadataReview:      {{resource.Media, `{"handle":"m1","gramps_id":"O1","mime":"image/png","desc":"Register page","attribute_list":[]}`}},
	RuleMediaUnattached:          {{resource.Media, `{"handle":"m1","gramps_id":"O1","mime":"text/plain","desc":"Letter"}`}},
	RuleMediaTranscriptionReview: {{resource.Media, `{"handle":"m1","gramps_id":"O1","mime":"image/png","desc":"Register page","note_list":[]}`}},
	RuleNoteHTMLEntities:         {{resource.Notes, `{"handle":"n1","gramps_id":"N1","type":"Research","text":{"string":"Smith &amp; Sons","tags":[]}}`}},
	RuleNoteImportDate:           {{resource.Notes, `{"handle":"n1","gramps_id":"N1","type":"General","text":{"string":"Original date: D.+18281123..+00000000..","tags":[]}}`}},
	RuleNoteTypeVariant: {
		{resource.Notes, `{"handle":"n1","gramps_id":"N1","type":"Source Text","text":{"string":"Register row","tags":[]}}`},
		{resource.Notes, `{"handle":"n2","gramps_id":"N2","type":"Source text","text":{"string":"Another row","tags":[]}}`},
	},
	RuleNoteDuplicate: {
		{resource.Notes, `{"handle":"n1","gramps_id":"N1","type":"Research","text":{"string":"` + auditFixtureText + `","tags":[]}}`},
		{resource.Notes, `{"handle":"n2","gramps_id":"N2","type":"Research","text":{"string":"` + auditFixtureText + `","tags":[]}}`},
		{resource.People, `{"handle":"p1","gramps_id":"I1","note_list":["n1","n2"]}`},
	},
	RuleCitationDuplicate: {
		{resource.Sources, `{"handle":"s1","gramps_id":"S1","title":"Parish register of Synthetic","author":"Clerk"}`},
		{resource.Citations, `{"handle":"c1","gramps_id":"C1","page":"Entry 4","source_handle":"s1"}`},
		{resource.Citations, `{"handle":"c2","gramps_id":"C2","page":"Entry 4","source_handle":"s1"}`},
	},
	RuleSourceDuplicate: {
		{resource.Sources, `{"handle":"s1","gramps_id":"S1","title":"Parish register of Synthetic","author":"Clerk"}`},
		{resource.Sources, `{"handle":"s2","gramps_id":"S2","title":"Parish register of Synthetic","author":"Clerk"}`},
	},
	RuleMediaDuplicate: {
		{resource.Media, `{"handle":"m1","gramps_id":"O1","mime":"image/png","desc":"Scan","checksum":"same"}`},
		{resource.Media, `{"handle":"m2","gramps_id":"O2","mime":"image/png","desc":"Scan copy","checksum":"same"}`},
	},
	RuleEventVitalRepeated: {
		{resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Birth","place":"a","citation_list":[]}`},
		{resource.Events, `{"handle":"e2","gramps_id":"E2","type":"Birth","place":"b","citation_list":[]}`},
		{resource.People, `{"handle":"p1","gramps_id":"I1","event_ref_list":[{"ref":"e1","role":"Primary"},{"ref":"e2","role":"Primary"}]}`},
	},
	RuleFamilyEventLinkRepeated: {
		{resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Marriage"}`},
		{resource.Families, `{"handle":"f1","gramps_id":"F1","event_ref_list":[{"ref":"e1","role":"Family"},{"ref":"e1","role":"Primary"}]}`},
	},
	RuleFamilyEventLinkMultiple: {
		{resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Marriage"}`},
		{resource.Events, `{"handle":"e2","gramps_id":"E2","type":"Marriage"}`},
		{resource.Families, `{"handle":"f1","gramps_id":"F1","event_ref_list":[{"ref":"e1","role":"Family"},{"ref":"e1","role":"Primary","citation_list":["c"]},{"ref":"e2","role":"Family"},{"ref":"e2","role":"Primary"}]}`},
	},
	RuleEventDuplicate: {
		{resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Residence","place":"a","citation_list":["c"]}`},
		{resource.Events, `{"handle":"e2","gramps_id":"E2","type":"Residence","place":"a","citation_list":["c"]}`},
		{resource.People, `{"handle":"p1","gramps_id":"I1","event_ref_list":[{"ref":"e1","role":"Primary"},{"ref":"e2","role":"Primary"}]}`},
	},
}

// The golden findings also pin finding IDs, which accepted-finding files store.
func TestEveryAuditRuleIsRegisteredWithOneCheckAndFiresOnItsFixture(t *testing.T) {
	seen := map[RuleID]bool{}
	findings := map[RuleID][]resource.Object{}
	for _, rule := range auditRules() {
		if seen[rule.ID] || (rule.record == nil) == (rule.scan == nil) || rule.record != nil && rule.collection == (resource.Type{}) || rule.Kind != "structural" && rule.Kind != "review" {
			t.Fatalf("rule %s must be registered once with exactly one check", rule.ID)
		}
		seen[rule.ID] = true
		t.Run(string(rule.ID), func(t *testing.T) {
			fixture, ok := auditRuleFixtures[rule.ID]
			if !ok {
				t.Fatal("registered rule has no fixture")
			}
			d := newAuditData()
			for _, record := range fixture {
				auditSeed(t, d, record.kind, record.body)
			}
			result := auditReport(t, d, string(rule.ID))
			findings[rule.ID] = auditFindings(result, string(rule.ID))
			if result.Obj("rule_counts").Str(string(rule.ID)) == "" || len(findings[rule.ID]) == 0 {
				t.Fatal("rule did not fire on its fixture", result["records"])
			}
		})
	}
	if len(seen) != len(auditRuleFixtures) {
		t.Fatal("fixtures name unregistered rules")
	}
	golden.JSON(t, "rule_findings.json", findings)
}

func TestAuditRejectsUnregisteredRuleIDs(t *testing.T) {
	if err := (AuditOptions{All: true, Rules: []string{"made-up"}}).Validate(); err == nil || !strings.Contains(err.Error(), "unknown audit rule") {
		t.Fatal("unregistered rule selected", err)
	}
	entry := `{"accepted":[{"id":"sha256:` + strings.Repeat("a", 64) + `","rule":"made-up","reason":"Reviewed","records":[]}]}`
	if _, err := ParseAuditAcceptance([]byte(entry)); err == nil || !strings.Contains(err.Error(), "unknown audit rule") {
		t.Fatal("acceptance entry for an unregistered rule accepted", err)
	}
	if _, err := ParseAuditAcceptance([]byte(strings.Replace(entry, "made-up", string(RuleEventUncited), 1))); err != nil {
		t.Fatal(err)
	}
}

func TestAuditDefaultSelectsEveryRule(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Birth","place":"","citation_list":[]}`)
	for _, tc := range []struct {
		name           string
		rules          []string
		uncited, place int
	}{
		{"default", nil, 1, 1},
		{"other rule", []string{string(RuleEventUncited)}, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := auditReport(t, d, tc.rules...)
			for rule, want := range map[RuleID]int{RuleEventUncited: tc.uncited, RuleEventPlaceEmpty: tc.place} {
				if got := len(auditFindings(result, string(rule))); got != want {
					t.Fatalf("%s findings = %d, want %d", rule, got, want)
				}
			}
			if tc.rules == nil && len(resource.HandleValues(result, "rules")) != len(AuditRules()) {
				t.Fatal("default selection excluded a registered rule", result["rules"])
			}
		})
	}
}

func TestAuditSkipsDuplicateIdentitiesWithoutDuplicateRules(t *testing.T) {
	d := newAuditData()
	// Computing this source's identity fails: its note was never read.
	auditSeed(t, d, resource.Sources, `{"handle":"s1","gramps_id":"S1","title":"Parish register of Synthetic","author":"Clerk","note_list":["unread"]}`)
	if err := d.indexOwners(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.report(AuditOptions{All: true, Rules: []string{string(RuleCitationLocatorEmpty)}}); err != nil {
		t.Fatal("identities computed without a duplicate rule", err)
	}
	if _, _, err := d.report(AuditOptions{All: true, Rules: []string{string(RuleSourceDuplicate)}}); err == nil {
		t.Fatal("source-duplicate did not compare the source")
	}
}

func TestAuditReportsStaleAcceptanceOnlyForWholeTreeRules(t *testing.T) {
	d := newAuditData()
	auditSeed(t, d, resource.Events, `{"handle":"e1","gramps_id":"E1","type":"Birth","place":"pl","citation_list":[]}`)
	if err := d.indexOwners(); err != nil {
		t.Fatal(err)
	}
	stale := AuditAcceptedFinding{ID: "sha256:" + strings.Repeat("b", 64), Rule: RuleEventUncited, Reason: "Resolved since", Records: []AuditAcceptedRecord{}}
	other := AuditAcceptedFinding{ID: "sha256:" + strings.Repeat("c", 64), Rule: RuleMediaTitleEmpty, Reason: "Not run", Records: []AuditAcceptedRecord{}}
	accepted := &AuditAcceptance{Accepted: []AuditAcceptedFinding{other, stale}}
	for _, options := range []AuditOptions{{All: true, Rules: []string{string(RuleEventUncited)}, Accepted: accepted}, {Subjects: []string{"event:E1"}, Rules: []string{string(RuleEventUncited)}, Accepted: accepted}} {
		typed, _, err := d.report(options)
		if err != nil {
			t.Fatal(err)
		}
		result, _ := resource.ObjectOf(typed)
		acceptance := result.Obj("acceptance")
		entries := resource.List(acceptance["stale"])
		if options.All && (len(entries) != 1 || entries[0].Str("id") != stale.ID || entries[0].Str("rule") != string(RuleEventUncited)) {
			t.Fatal("whole-tree audit missed or overreported stale entries", acceptance)
		}
		if !options.All && acceptance["stale"] != nil {
			t.Fatal("scoped audit claimed stale entries", acceptance)
		}
	}
}
