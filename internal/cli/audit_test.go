package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func auditServer(t *testing.T, changed bool) (*grampsfake.Server, []string) {
	t.Helper()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", grampsfake.Token)
	fake := grampsfake.New(t)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method != "GET" {
			t.Errorf("audit sent a mutation: %s %s", r.Method, r.URL.Path)
		}
		next(w, r)
	})
	if changed {
		// Every boundary read follows another native transaction.
		fake.Override("GET /api/transactions/history/{$}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
			fake.SeedJSON(t, "tags", `{"handle":"concurrent","name":"Concurrent edit"}`)
			next(w, r)
		})
	}
	return fake, []string{"--url", fake.URL, "--config", filepath.Join(t.TempDir(), "session.json")}
}

func TestAuditRulesAndInvalidSelectionsAreOffline(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	out, _, err := execute(t, "", "audit", "rules")
	if err != nil || !strings.Contains(out, "note-duplicate") || !strings.Contains(out, "event-place-empty") || !strings.Contains(out, `"complete":true`) {
		t.Fatal(out, err)
	}
	for _, args := range [][]string{
		{"audit", "run"},
		{"audit", "run", "--all", "--subject", "person:I1"},
		{"audit", "run", "--subject", "place:P1"},
		{"audit", "run", "--all", "--rule", "unknown"},
		{"audit", "run", "--all", "--limit", "-1"},
	} {
		if _, _, err := execute(t, "", args...); err == nil || strings.Contains(err.Error(), "login session") {
			t.Fatal("selection was not rejected before authentication", args, err)
		}
	}
}

func TestMCPAuditFlagsTextYearLists(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	for i, date := range []string{
		`{"modifier":6,"text":"1880 1881 1883","sortval":0}`,
		`{"modifier":6,"text":"1870,\u00a01872","sortval":0}`,
		`{"modifier":6,"text":"1880","sortval":0}`,
		`{"modifier":6,"text":"Harvest of 1880","sortval":0}`,
		`{"modifier":6,"text":"1880–1883","sortval":0}`,
		`{"modifier":5,"text":"1880 1881 1883","dateval":[0,0,1880,false,0,0,1883,false]}`,
		`null`,
	} {
		fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"e%d","gramps_id":"E%d","type":"Residence","date":%s}`, i+1, i+1, date))
	}

	out, failed := callTool(t, session, "gramps_read", map[string]any{
		"args": []string{"audit", "run", "--all", "--rule", "event-date-year-list"},
	})
	findings, err := audit.DecodeRunFindings([]byte(out))
	if failed || err != nil || len(findings) != 2 {
		t.Fatal(out, err)
	}
	want := map[string]string{"E1": "1880 1881 1883", "E2": "1870,\u00a01872"}
	for _, finding := range findings {
		if finding.Rule != audit.RuleEventDateYearList || finding.Kind != "review" || len(finding.Records) != 1 {
			t.Fatal(finding)
		}
		record := finding.Records[0]
		date, ok := want[record.GrampsID]
		if !ok || finding.Details.Str("date") != date || record.Path != "date.text" {
			t.Fatal(finding)
		}
		delete(want, record.GrampsID)
	}
}

func TestAuditComparesAgeOnThePersonsEventReference(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "events", `{"handle":"birth","gramps_id":"E1","type":"Birth","date":{"dateval":[0,0,1870,false]}}`)
	fake.SeedJSON(t, "events", `{"handle":"burial","gramps_id":"E2","type":"Burial","date":{"dateval":[15,8,1939,false]}}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":0,"event_ref_list":[{"ref":"birth","role":"Primary"},{"ref":"burial","role":"Primary","attribute_list":[{"type":"Age","value":"64 years"},{"type":"Age","value":"64"},{"type":"Age","value":"about 63"}]}]}`)
	fake.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","birth_ref_index":0,"event_ref_list":[{"ref":"birth","role":"Primary"},{"ref":"burial","role":"Witness","attribute_list":[{"type":"Age","value":"68"}]}]}`)
	args := []string{"audit", "run", "--rule", "event-age-conflict", "--subject", "person:I1", "--subject", "person:I2"}
	out, _, err := execute(t, "", append(base, args...)...)
	if err != nil {
		t.Fatal(out, err)
	}
	findings, err := audit.DecodeRunFindings([]byte(out))
	if err != nil || len(findings) != 1 {
		t.Fatal(out, err)
	}
	finding := findings[0]
	if finding.Kind != "review" || finding.Details.Str("reported_age") != "64" ||
		finding.Details.Str("minimum_age") != "68" || finding.Details.Str("maximum_age") != "69" {
		t.Fatal(finding)
	}
	var ids []string
	for _, record := range finding.Records {
		ids = append(ids, record.GrampsID)
	}
	if strings.Join(ids, ",") != "E1,E2,I1" {
		t.Fatal(ids)
	}
	commandText(t, base, args, "Recorded age (years)", "Possible age (years)", "68–69")
}

func TestAuditRecognizesStandaloneAgesInVitalDescriptions(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "events", `{"handle":"birth","gramps_id":"EB","type":"Birth","date":{"dateval":[10,2,1870,false]}}`)
	for i, description := range []string{
		"Buried in the parish cemetery. Reported age: 64 years.",
		"Aged 64; husband of Rose.",
		"The daughter, aged 64, witnessed the burial.",
		"The daughter was present. Aged about 64.",
		"Aged 64 months.",
		"Age 64. Age given as 65.",
		"Age 64.5.",
	} {
		fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"e%d","gramps_id":"E%d","type":"Burial","date":{"dateval":[15,8,1939,false]},"description":%q}`, i+1, i+1, description))
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"p%d","gramps_id":"I%d","birth_ref_index":0,"event_ref_list":[{"ref":"birth","role":"Primary"},{"ref":"e%d","role":"Primary"}]}`, i+1, i+1, i+1))
	}
	out, _, err := execute(t, "", append(base, "audit", "run", "--all", "--rule", "event-age-conflict")...)
	if err != nil {
		t.Fatal(out, err)
	}
	findings, err := audit.DecodeRunFindings([]byte(out))
	if err != nil || len(findings) != 2 {
		t.Fatal(out, err)
	}
	want := map[string]bool{"I1": true, "I2": true}
	for _, finding := range findings {
		owner := finding.Records[len(finding.Records)-1].GrampsID
		if !want[owner] || finding.Details.Str("reported_age") != "64" || finding.Details.Str("minimum_age") != "69" || !strings.Contains(finding.Details.Str("basis"), "description") {
			t.Fatal(finding)
		}
		delete(want, owner)
	}
}

func TestAuditScopeKeepsExplicitRootsInInputOrder(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Synthetic source"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s1","page":"Synthetic page"}`)
	for _, refs := range [][4]string{
		{"source:S1", "citation:C1", "S1", "C1"},
		{"citation:C1", "source:S1", "C1", "S1"},
	} {
		out, _, err := execute(t, "", append(base, "audit", "run", "--subject", refs[0], "--subject", refs[1])...)
		if err != nil {
			t.Fatal(out, err)
		}
		var result resource.Object
		if err := jsoninput.Decode([]byte(out), &result); err != nil {
			t.Fatal(out, err)
		}
		roots := resource.List(result.Obj("scope")["roots"])
		if len(roots) != 2 || roots[0].Str("gramps_id") != refs[2] || roots[1].Str("gramps_id") != refs[3] {
			t.Fatalf("explicit roots for %v: %v", refs[:2], roots)
		}
	}
}

func TestAuditSkipsOrdinaryNotesInTaskDescriptionAnnotations(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	fake.SeedJSON(t, "sources", `{"handle":"task","gramps_id":"S1","title":"Synthetic task","tag_list":["todo"],"note_list":["n"]}`)
	fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","type":"General","text":{"string":"Example &amp; example."}}`)
	base = append(base, "audit", "run", "--rule", "note-html-entities")
	for _, scope := range [][]string{{"--subject", "note:N1"}, {"--all"}} {
		out, _, err := execute(t, "", append(base, scope...)...)
		if err != nil {
			t.Fatal(out, err)
		}
		var result resource.Object
		if err := jsoninput.Decode([]byte(out), &result); err != nil {
			t.Fatal(out, err)
		}
		findings := resource.List(result["records"])
		if len(findings) != 1 || findings[0].Obj("details")["task_description_for"] != nil {
			t.Fatal("ordinary note should have one finding without task annotation", out)
		}
	}
}

func TestRunEvidenceAuditHonorsCancellationWithoutCobra(t *testing.T) {
	t.Parallel()
	fake := grampsfake.New(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := audit.NewReader(fake.Client()).Evidence(ctx, audit.AuditOptions{All: true})
	if !errors.Is(err, context.Canceled) || result.Scope.Complete || len(fake.Requests()) != 0 {
		t.Fatal("cancelled audit performed reads or returned a completed result", result, err)
	}
}

func TestAuditPersonScopeBatchesEvidenceAndUsesOtherCitationTranscription(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Anne","citation_list":["c1"]},"event_ref_list":[{"ref":"e1"}],"family_list":["f"]}`)
	fake.SeedJSON(t, "families", `{"handle":"f","gramps_id":"F1","child_ref_list":[{"ref":"other"}],"event_ref_list":[{"ref":"ef"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"other","gramps_id":"I2","event_ref_list":[{"ref":"e2"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","citation_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Death","citation_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"ef","gramps_id":"EF","type":"Marriage","citation_list":[]}`)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register volume one"}`)
	fake.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Separate collection"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s1","page":"p. 10, entry 2","media_list":[{"ref":"m"}]}`)
	fake.SeedJSON(t, "citations", `{"handle":"c2","gramps_id":"C2","source_handle":"s2","page":"p. 10, entry 3","media_list":[{"ref":"m"}],"note_list":["n"]}`)
	fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","type":"Transcript","text":{"string":"Verified transcription — relevant original register page, visually checked. Anne, daughter of Robert.","tags":[]}}`)
	fake.SeedJSON(t, "media", `{"handle":"m","gramps_id":"O1","mime":"image/jpeg","desc":"Shared register page","checksum":"sum","note_list":[]}`)
	out, _, err := execute(t, "", append(base, "audit", "run", "--subject", "person:I1")...)
	if err != nil {
		t.Fatal(out, err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result["scope_complete"] != true || result["complete"] != true || result.Obj("inspected").Str("people") != "1" || result.Obj("inspected").Str("families") != "1" || result.Obj("context").Str("citations") != "1" || result.Obj("transcription_coverage").Str("declared_checked") != "1" {
		t.Fatal(result)
	}
	if result.Obj("rule_counts").Str("event-uncited") != "2" || strings.Contains(out, `"gramps_id":"E2"`) || strings.Contains(out, `"rule":"media-transcription-review"`) {
		t.Fatal("scope or shared transcription coverage lost", out)
	}
	for _, request := range fake.Requests() {
		if request.Path == "/api/people/" && request.Query.Get("handles") != "" {
			t.Fatal("audit recursively selected relatives", request)
		}
	}
}

func TestAuditSourceAndWholeTreeScopesKeepFindingTotals(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "sources", `{"handle":"s","gramps_id":"S1","title":"Collection","author":"Archive"}`)
	fake.SeedJSON(t, "sources", `{"handle":"other","gramps_id":"S2","title":"Other collection"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s","page":"Collection"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c2","gramps_id":"C2","source_handle":"s","page":""}`)
	fake.SeedJSON(t, "citations", `{"handle":"c3","gramps_id":"C3","source_handle":"other","page":""}`)
	out, _, err := execute(t, "", append(base, "audit", "run", "--source", "S1", "--limit", "1")...)
	if err != nil {
		t.Fatal(out, err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.Str("total") != "2" || result.Str("count") != "1" || result["complete"] != false || result["scope_complete"] != true || result.Obj("inspected").Str("citations") != "2" {
		t.Fatal(result)
	}
	out, _, err = execute(t, "", append(base, "audit", "run", "--all", "--rule", "citation-locator-empty")...)
	if err != nil {
		t.Fatal(out, err)
	}
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.Str("total") != "2" || result["complete"] != true || result.Obj("scope")["all"] != true || result.Str("transaction") != fake.LatestTransaction() {
		t.Fatal(result)
	}
}

func TestAuditRefusesChangingTreeAndUnreadableEvidence(t *testing.T) {
	t.Parallel()
	for _, all := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed-all-%t", all), func(t *testing.T) {
			fake, base := auditServer(t, true)
			fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","event_ref_list":[]}`)
			args := []string{"audit", "run", "--subject", "person:I1"}
			if all {
				args = []string{"audit", "run", "--all"}
			}
			out, _, err := execute(t, "", append(base, args...)...)
			if err == nil || !strings.Contains(err.Error(), "changed") || out != "" {
				t.Fatal("changing reads emitted a completed report", out, err)
			}
			if !all && !strings.Contains(err.Error(), "history list --after-id") {
				t.Fatal("a changed scope did not point to the intervening changes", err)
			}
		})
	}
	t.Run("unreadable", func(t *testing.T) {
		fake, base := auditServer(t, false)
		fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","citation_list":["missing"]}`)
		out, _, err := execute(t, "", append(base, "audit", "run", "--subject", "person:I1")...)
		if err == nil || !strings.Contains(err.Error(), "missing or private") || out != "" {
			t.Fatal("missing evidence was treated as inspected", out, err)
		}
	})
}

func TestAuditSummaryAcceptanceAndTaskDescriptions(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Anne"},"event_ref_list":[{"ref":"e1"}],"note_list":["n"]}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","citation_list":[]}`)
	fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","type":"To Do","text":{"string":"Copy the Smith &amp; Sons ledger.","tags":[]}}`)
	fake.SeedJSON(t, "sources", `{"handle":"task","gramps_id":"S9","title":"Preserve media","tag_list":["todo"],"note_list":["n"],"attribute_list":[{"type":"Status","value":"Done"}]}`)
	decode := func(out string) resource.Object {
		t.Helper()
		var result resource.Object
		if err := jsoninput.Decode([]byte(out), &result); err != nil {
			t.Fatal(out, err)
		}
		return result
	}
	out, _, err := execute(t, "", append(base, "audit", "run", "--subject", "person:I1", "--summary")...)
	if err != nil {
		t.Fatal(out, err)
	}
	if summary := decode(out); summary["records"] != nil || summary.Str("total") != "4" || summary.Obj("rule_counts").Str("event-uncited") != "1" || summary.Obj("rule_counts").Str("note-html-entities") != "1" {
		t.Fatal("summary kept findings or lost counts", out)
	}
	out, _, err = execute(t, "", append(base, "audit", "run", "--subject", "person:I1", "--rule", "note-html-entities")...)
	if err != nil {
		t.Fatal(out, err)
	}
	result := decode(out)
	finding := resource.List(result["records"])[0]
	tasks := resource.List(finding.Obj("details")["task_description_for"])
	if len(tasks) != 1 || tasks[0].Str("gramps_id") != "S9" || tasks[0].Str("status") != "Done" {
		t.Fatal("task description not identified", out)
	}
	file := filepath.Join(t.TempDir(), "accepted.json")
	if out, _, err := execute(t, "", append(base, "audit", "accept", "--file", file, "--reason", "Closed task summary", "--subject", "person:I1", "sha256:"+strings.Repeat("a", 64))...); err == nil {
		t.Fatal("accepted a finding absent from the scope", out)
	}
	out, _, err = execute(t, "", append(base, "audit", "accept", "--file", file, "--reason", "Closed task summary", "--subject", "person:I1", "--rule", "note-html-entities", finding.Str("id"))...)
	if err != nil || decode(out).Str("entries") != "1" {
		t.Fatal(out, err)
	}
	out, _, err = execute(t, "", append(base, "audit", "run", "--subject", "person:I1", "--rule", "event-uncited", "--accepted", file)...)
	if err != nil {
		t.Fatal(out, err)
	}
	if result := decode(out); result.Str("total") != "1" || result.Obj("acceptance").Str("accepted") != "0" || strings.Contains(out, finding.Str("id")) {
		t.Fatal("audit counted an acceptance for an unselected rule", out)
	}
	out, _, err = execute(t, "", append(base, "audit", "run", "--all", "--rule", "event-uncited", "--accepted", file)...)
	if err != nil || len(resource.List(decode(out).Obj("acceptance")["stale"])) != 0 {
		t.Fatal("whole-tree audit marked the unselected rule's acceptance stale", out, err)
	}
	out, _, err = execute(t, "", append(base, "audit", "run", "--subject", "person:I1", "--accepted", file)...)
	if err != nil {
		t.Fatal(out, err)
	}
	if result := decode(out); result.Str("total") != "3" || result.Obj("acceptance").Str("accepted") != "1" || strings.Contains(out, finding.Str("id")) {
		t.Fatal("audit did not hide the accepted finding", out)
	}
	if _, _, err := execute(t, "", append(base, "audit", "run", "--subject", "person:I1", "--show-accepted")...); err == nil {
		t.Fatal("--show-accepted without --accepted was allowed")
	}
}

func TestAuditNoteSubjectReadsEveryOwnerOfAnImportDate(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"General","text":{"string":"Original date: 21 AUG 1862","tags":[]}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"General","text":{"string":"Original date: 21 AUG 1862","tags":[]}}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Death","date":{"_class":"Date","calendar":0,"modifier":0,"quality":0,"dateval":[21,8,1862,false],"newyear":0,"sortval":0,"text":""},"note_list":["n1","n2"]}`)
	fake.SeedJSON(t, "media", `{"handle":"m1","gramps_id":"O1","desc":"Register page","note_list":["n2"]}`)
	out, _, err := execute(t, "", append(base, "audit", "run", "--subject", "note:N1", "--subject", "note:N2", "--rule", "note-import-date")...)
	if err != nil {
		t.Fatal(out, err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	relations := map[string]string{}
	for _, finding := range resource.List(result["records"]) {
		relations[resource.List(finding["records"])[0].Str("gramps_id")] = finding.Str("class")
	}
	if relations["N1"] != "duplicates_owner_date" || relations["N2"] != "other_owner" {
		t.Fatal("a note subject was judged without all its owners", relations)
	}
	if classes := result.Obj("class_counts").Obj("note-import-date"); len(classes) != 2 || classes.Str("duplicates_owner_date") != "1" || classes.Str("other_owner") != "1" {
		t.Fatal("findings were not counted by class", out)
	}
	out, _, err = execute(t, "", append(base, "audit", "run", "--subject", "note:N1", "--summary")...)
	if err != nil {
		t.Fatal(out, err)
	}
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if scope := result.Obj("scope"); scope["roots"] != nil || scope.Str("root_count") != "1" {
		t.Fatal("summary kept its root records", out)
	}
	if classes := result.Obj("class_counts"); len(classes) != 1 || classes.Obj("note-import-date").Str("duplicates_owner_date") != "1" {
		t.Fatal("summary lost its class counts, or counted a rule without classes", out)
	}
	text := commandText(t, base, []string{"audit", "run", "--subject", "note:N1", "--subject", "note:N2", "--rule", "note-import-date", "--summary"}, "Findings by rule", "Class")
	if !regexp.MustCompile(`note-import-date\s+2\n\s+duplicates_owner_date\s+1\n\s+other_owner\s+1\n`).MatchString(text) {
		t.Fatal("classes are not listed under their rule", text)
	}
}
