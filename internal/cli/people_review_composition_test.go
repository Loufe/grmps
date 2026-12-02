package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func reviewSeed(t *testing.T, fake *grampsfake.Server) {
	t.Helper()
	fake.SeedJSON(t, "tags", `{"handle":"todo","name":"ToDo"}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Anne","citation_list":["c1"]},"alternate_names":[{"first_name":"Annie","citation_list":[]}],"event_ref_list":[{"ref":"e1","role":"Primary","citation_list":["c1","c2"],"private":true,"unknown":9007199254740993},{"ref":"e1","role":"Witness","citation_list":[]}],"birth_ref_index":0,"death_ref_index":-1,"family_list":["f1"],"note_list":["n1","research"]}`)
	fake.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","primary_name":{"first_name":"Unrelated"},"event_ref_list":[{"ref":"e2"}],"note_list":["n2"]}`)
	fake.SeedJSON(t, "people", `{"handle":"child","gramps_id":"I3","primary_name":{"first_name":"Child"},"event_ref_list":[{"ref":"e3"}],"note_list":["n2"]}`)
	fake.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","father_handle":"p1","child_ref_list":[{"ref":"child","frel":"Birth","mrel":"Unknown","citation_list":["c1"]}],"event_ref_list":[{"ref":"ef","role":"Family"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","citation_list":["c1"]}`)
	fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Death","citation_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"e3","gramps_id":"E3","type":"Death","citation_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"ef","gramps_id":"EF","type":"Marriage","citation_list":[]}`)
	fake.SeedJSON(t, "sources", `{"handle":"source","gramps_id":"S1","title":"Original register"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"source","page":"entry 1"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c2","gramps_id":"C2","source_handle":"source","page":"entry 2"}`)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"To Do","text":{"string":"Retrieve Anne birth record"}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"To Do","text":{"string":"Retrieve another death record"}}`)
	fake.Seed(t, "notes", resource.Object{"handle": "research", "gramps_id": "N3", "type": "Research", "text": map[string]any{"string": strings.Repeat("é", 400)}})
	for _, task := range []string{
		`{"handle":"task1","gramps_id":"T1","title":"Anne birth","tag_list":["todo"],"note_list":["n1"],"attribute_list":[{"type":"Status","value":"Open"},{"type":"Priority","value":"1"}]}`,
		`{"handle":"task2","gramps_id":"T2","title":"Other person death","tag_list":["todo"],"note_list":["n2"],"attribute_list":[{"type":"Status","value":"Blocked"}]}`,
		`{"handle":"done","gramps_id":"T3","title":"Finished","tag_list":["todo"],"note_list":["n1"],"attribute_list":[{"type":"Status","value":"Done"}]}`,
		`{"handle":"noise","gramps_id":"T4","title":"Shared research is not a task subject","tag_list":["todo"],"note_list":["research"],"attribute_list":[{"type":"Status","value":"Open"}]}`,
	} {
		fake.SeedJSON(t, "sources", task)
	}
}

func decodeReview(t *testing.T, out string) resource.Object {
	t.Helper()
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err, out)
	}
	return result
}

func TestPeopleReviewComposesScopedEvidenceAndActualTaskSubjects(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	reviewSeed(t, fake)
	out, _, err := execute(t, "", append(base, "people", "review", "I1")...)
	if err != nil {
		t.Fatal(out, err)
	}
	result := decodeReview(t, out)
	profile := resource.List(result["records"])[0]
	if result.Str("count") != "1" || result.Str("total") != "1" || result["complete"] != true || result["scope_complete"] != true || result.Str("transaction") != fake.LatestTransaction() {
		t.Fatal("selection metadata lost", result)
	}
	events := resource.List(profile["events"])
	assertReviewParticipationEvidence(t, events)
	if resource.List(profile["names"])[0].Str("citations") != "1" || resource.List(profile["names"])[1].Str("citations") != "0" || resource.List(profile["notes"])[1]["truncated"] != true {
		t.Fatal("name counts or bounded notes lost", profile)
	}
	family := resource.List(profile["families"])[0]
	if family.Str("children") != "1" || events[2].Str("role") != "Family" || events[2].Str("owner") != "F1" {
		t.Fatal("family reference evidence lost", family)
	}
	tasks := profile.Obj("tasks")
	if tasks.Str("total") != "1" || tasks["complete"] != true || resource.List(tasks["records"])[0].Str("gramps_id") != "T1" {
		t.Fatal("tasks included another person, Done or unrelated note", tasks)
	}
	audit := profile.Obj("findings")
	if audit.Obj("inspected").Str("people") != "1" || audit.Obj("inspected").Str("families") != "1" || audit["scope_complete"] != true || audit["complete"] != true || audit["context"] == nil || audit["rule_counts"] == nil {
		t.Fatal("audit metadata or profile scope lost", audit)
	}
	if strings.Contains(out, `"gramps_id":"E2"`) || strings.Contains(out, `"gramps_id":"E3"`) || len(mutations(fake.Requests())) != 0 {
		t.Fatal("review expanded relatives or wrote native records", out)
	}
}

func assertReviewParticipationEvidence(t *testing.T, events []resource.Object) {
	t.Helper()
	if len(events) != 3 || events[0].Str("primary") != "birth" || events[0].Str("role") != "Primary" || events[1].Str("role") != "Witness" || events[0].Str("citations") != "1" || events[0].Str("reference_citations") != "2" || events[0].Str("citation_count") != "2" || events[0].Obj("reference").Str("unknown") != "9007199254740993" || events[0].Obj("reference")["private"] != true {
		t.Fatal("claim evidence/participation lost", events)
	}
}

// Each group counts distinct handles once; a citation supporting several
// groups counts in each, and a sibling's child link counts in none.
func TestPeopleReviewCountsCitationsByWhatTheySupport(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Example","citation_list":["name"]},"attribute_list":[{"type":"Occupation","value":"Miller","citation_list":["attribute","name"]}],"event_ref_list":[{"ref":"e1","citation_list":["event","participation"]},{"ref":"e1"}],"parent_family_list":["f1"],"family_list":["f2"]}`)
	fake.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","citation_list":["family"],"event_ref_list":[{"ref":"e2","citation_list":["family","family-participation"]}],"child_ref_list":[{"ref":"p1","citation_list":["child-link"]},{"ref":"sibling","citation_list":["excluded"]}]}`)
	fake.SeedJSON(t, "families", `{"handle":"f2","gramps_id":"F2","father_handle":"p1","citation_list":["partnership"]}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","citation_list":["event","event"]}`)
	fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Marriage","citation_list":["family-event"]}`)
	args := []string{"people", "review", "I1", "--audit=false"}
	result := executeImport(t, base, args...)
	profile := resource.List(result["records"])[0]
	if counts := profile.Obj("citations"); counts.Str("person") != "2" || counts.Str("events") != "5" || counts.Str("parentage") != "2" || counts.Str("families") != "1" || profile.Str("uncited_events") != "0" {
		t.Fatal("review citation counts", profile)
	}
	commandText(t, base, args, "person 2, events 5, parentage 2, families 1", "Uncited events: 0")
	for _, request := range fake.Requests() {
		if strings.HasPrefix(request.Path, "/api/citations/") {
			t.Fatal("counting citations fetched citation records", request)
		}
	}
}

func TestPeopleReviewSelectionFilesOrderAndSummaryAcceptance(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	reviewSeed(t, fake)
	list := filepath.Join(t.TempDir(), "people.txt")
	if err := os.WriteFile(list, []byte("# selected profiles\nI2 I1 I2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "", append(base, "people", "review", "@"+list)...)
	if err != nil {
		t.Fatal(out, err)
	}
	profiles := resource.List(decodeReview(t, out)["records"])
	if len(profiles) != 3 || profiles[0].Str("gramps_id") != "I2" || profiles[1].Str("gramps_id") != "I1" || profiles[2].Str("gramps_id") != "I2" || resource.List(profiles[0].Obj("tasks")["records"])[0].Str("gramps_id") != "T2" {
		t.Fatal("selection order or per-person task attribution lost", profiles)
	}
	run, err := resource.Encode(profiles[1].Obj("findings"))
	if err != nil {
		t.Fatal(err)
	}
	findings, err := audit.DecodeRunFindings(run)
	if err != nil {
		t.Fatal(err)
	}
	accepted, _, err := audit.AcceptAuditFindings(audit.AuditAcceptance{}, audit.RecheckResult{Findings: findings[:1]}, "Reviewed qualified claim")
	if err != nil {
		t.Fatal(err)
	}
	data, err := accepted.Encode()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "accepted.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute(t, "", append(base, "people", "review", "I1", "I2", "--limit", "1", "--summary", "--accepted", file)...)
	if err != nil {
		t.Fatal(out, err)
	}
	result := decodeReview(t, out)
	profile := resource.List(result["records"])[0]
	summary := profile.Obj("findings")
	if result.Str("count") != "1" || result.Str("total") != "2" || result["complete"] != false || result["scope_complete"] != true || summary["records"] != nil || summary.Obj("acceptance").Str("accepted") != "1" || profile["events"] == nil || summary.Str("total") == "" {
		t.Fatal("summary, acceptance or selection completeness lost", result)
	}
	after, err := os.ReadFile(file)
	if err != nil || string(after) != string(data) || len(mutations(fake.Requests())) != 0 {
		t.Fatal("review changed accepted dispositions or tree", err)
	}
}

func TestRunPeopleReviewCancellationAndChangingBoundary(t *testing.T) {
	t.Parallel()
	t.Run("cancelled", func(t *testing.T) {
		fake := grampsfake.New(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		value, err := runPeopleReview(ctx, fake.Client(), peopleReviewOptions{refs: []string{"I1"}})
		if !errors.Is(err, context.Canceled) || value.Records != nil || len(fake.Requests()) != 0 {
			t.Fatal("cancelled review performed reads or returned a report", value, err)
		}
	})
	// The audit's own pair of boundaries remains stable. Only the outer
	// boundary changes, proving the composition checks more than its audit.
	for _, boundaryValues := range [][]int{{1, 2, 2, 2}, {1, 1, 1, 2}} {
		t.Run(fmt.Sprint(boundaryValues), func(t *testing.T) {
			cleanEnvironment(t)
			setEnv(t, "GRAMPS_TOKEN", grampsfake.Token)
			fake := grampsfake.New(t)
			reviewSeed(t, fake)
			fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if r.Method != "GET" {
					t.Errorf("review sent mutation: %s %s", r.Method, r.URL.Path)
				}
				next(w, r)
			})
			// Boundary reads after an increase follow another native transaction.
			var boundaries atomic.Int64
			fake.Override("GET /api/transactions/history/{$}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if index := int(boundaries.Add(1)) - 1; index > 0 && index < len(boundaryValues) && boundaryValues[index] > boundaryValues[index-1] {
					fake.SeedJSON(t, "tags", fmt.Sprintf(`{"handle":"concurrent-%d","name":"Concurrent edit"}`, index))
				}
				next(w, r)
			})
			out, _, err := execute(t, "", "--url", fake.URL, "--config", filepath.Join(t.TempDir(), "session.json"), "people", "review", "I1")
			if err == nil || !strings.Contains(err.Error(), "changed during profile review") || ExitCode(err) != ExitConflict || out != "" {
				t.Fatal("changing composed read emitted report", out, err)
			}
		})
	}
}

func TestPeopleReviewInvalidOrMissingSelectionReturnsNoPartialReport(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	reviewSeed(t, fake)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"I1", "--limit", "-1"}, "--limit"}, {[]string{"handle:"}, ""},
		{[]string{"I1", "--audit=false", "--summary"}, "--summary requires --audit=true"},
		{[]string{"I1", "--audit=false", "--accepted", "unread-file.json"}, "--accepted requires --audit=true"},
	} {
		before := len(fake.Requests())
		out, _, err := execute(t, "", append(append(slices.Clone(base), "people", "review"), tc.args...)...)
		if err == nil || out != "" || len(fake.Requests()) != before || !strings.Contains(err.Error(), tc.want) || ExitCode(err) != ExitUsage {
			t.Fatal("invalid selection performed reads, returned report or named the wrong flag", tc.args, out, err)
		}
	}
	out, _, err := execute(t, "", append(base, "people", "review", "I1", "MISSING")...)
	if err == nil || out != "" || len(mutations(fake.Requests())) != 0 {
		t.Fatal("missing selection returned partial report or wrote records", out, err)
	}
}
