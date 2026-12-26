package cli

import (
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

const locatorTestTitle = "Sample marriages, 1900–1910"

const locatorTestURL = "https://www.familysearch.org/ark:/61903/1:1:TEST-123"

func seedLocatorWitness(t *testing.T, fake *grampsfake.Server) {
	t.Helper()
	fake.Seed(t, "sources", resource.Object{"handle": "s1", "gramps_id": "S1", "title": locatorTestTitle})
	fake.Seed(t, "notes", resource.Object{
		"handle": "n1", "gramps_id": "N1", "type": "Source Text",
		"text": resource.Object{"string": locatorTestTitle + "\n" + locatorTestURL + "\nhttps://familysearch.org/pal:/MM9.1.1/TEST-123"},
	})
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"General","text":{"string":"Keep original transcription."}}`)
}

func seedLocatorCitation(t *testing.T, fake *grampsfake.Server, id int, source, page string, notes ...string) {
	t.Helper()
	links := make([]any, len(notes))
	for i, handle := range notes {
		links[i] = handle
	}
	fake.Seed(t, "citations", resource.Object{
		"handle": fmt.Sprintf("citation%02d", id), "gramps_id": fmt.Sprintf("C%02d", id),
		"source_handle": source, "page": page, "note_list": links, "future": "preserve",
	})
}

func TestAuditPlanLocatorsSavesOneBoundedGuardedPlan(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	seedLocatorWitness(t, fake)
	for id := 1; id <= 27; id++ {
		seedLocatorCitation(t, fake, id, "s1", "", "n2", "n1")
	}
	seedLocatorCitation(t, fake, 28, "s1", "Search result", "n1")
	seedLocatorCitation(t, fake, 29, "s1", "Register entry 12", "n1")
	seedLocatorCitation(t, fake, 30, "s1", "", "missing")
	path := filepath.Join(t.TempDir(), "locators.json")
	args := append(slices.Clone(base), "audit", "plan-locators", "--all", "--output", path)
	out, _, err := execute(t, "", args...)
	var result auditLocatorPlanResult
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.Findings != 28 || result.Eligible != 27 || result.Pending != 2 || result.Planned != 25 || result.Plan != path {
		t.Fatalf("unexpected locator result: %s %v", out, err)
	}
	if len(result.Exceptions) != 1 || result.Exceptions[0].Reason != "linked note missing" || result.Proposals[0].Note.GrampsID != "N1" || result.Proposals[0].URL != locatorTestURL {
		t.Fatal(result.Exceptions, result.Proposals[0])
	}
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil || len(plan.Steps) != 25 || len(plan.Guards) != 3 || plan.Limits.MaxRecordChanges != 25 || plan.Completed != 0 {
		t.Fatal(plan.Work(), plan.Completed, plan.Limits, err)
	}
	guards := map[string]bool{}
	for _, guard := range plan.Guards {
		guards[guard.Record.Str("handle")] = true
	}
	if !reflect.DeepEqual(guards, map[string]bool{"n1": true, "n2": true, "s1": true}) {
		t.Fatal(guards)
	}
	for _, step := range plan.Steps {
		expected := maps.Clone(step.Before)
		expected["page"] = "FamilySearch historical record TEST-123"
		if step.Type != resource.Citations || step.Before.Str("page") != "" || !reflect.DeepEqual(step.After, expected) {
			t.Fatal(step)
		}
	}
	if out, _, err := execute(t, "", append(base, "reconcile", "check", path)...); err != nil {
		t.Fatal(out, err)
	}
	if _, _, err := execute(t, "", args...); err == nil {
		t.Fatal("existing plan file was overwritten")
	}
	if changed := mutations(fake.Requests()); len(changed) != 0 {
		t.Fatal(changed)
	}
}

func TestAuditPlanLocatorsKeepsOneSourceAndHonorsWriteLimits(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	seedLocatorWitness(t, fake)
	fake.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Find a Grave — Canadian memorial pages and Ancestry index"}`)
	fake.SeedJSON(t, "notes", `{"handle":"n3","gramps_id":"N3","type":"Source text","text":{"string":"Canada, Find a Grave® Index, 1600s-Current\nhttps://www.findagrave.com/memorial/12345/sample-memorial"}}`)
	seedLocatorCitation(t, fake, 1, "s1", "", "n1")
	seedLocatorCitation(t, fake, 2, "s2", "", "n3")
	seedLocatorCitation(t, fake, 3, "s2", "", "n3")
	for _, test := range []struct {
		name    string
		args    []string
		scope   int
		source  string
		page    string
		maximum int
	}{
		{"whole scope", []string{"--all"}, 3, "S1", "FamilySearch historical record TEST-123", 25},
		{"limited source", []string{"--source", "S2", "--max-record-changes", "1"}, 2, "S2", "Find a Grave memorial 12345", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "locators.json")
			args := append(slices.Clone(base), "audit", "plan-locators", "--output", path)
			out, _, err := execute(t, "", append(args, test.args...)...)
			var result auditLocatorPlanResult
			if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.Eligible != test.scope || result.Planned != 1 || result.Pending != test.scope-1 || result.Source == nil || result.Source.GrampsID != test.source {
				t.Fatalf("unexpected locator result: %s %v", out, err)
			}
			plan, err := reconcile.Load(t.Context(), path)
			if err != nil || len(plan.Steps) != 1 || plan.Steps[0].After.Str("page") != test.page || plan.Limits.MaxRecordChanges != test.maximum {
				t.Fatal(plan.Steps, plan.Limits, err)
			}
		})
	}
}

func TestAuditPlanLocatorsRefusesUncertainEvidence(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	seedLocatorWitness(t, fake)
	fake.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"U.S., Find a Grave Index, 1600s-Current"}`)
	fake.SeedJSON(t, "sources", `{"handle":"s3","gramps_id":"S3","title":"Sample marriages, 1900–1910","private":true}`)
	fake.SeedJSON(t, "notes", `{"handle":"n3","gramps_id":"N3","type":"Source Text","text":{"string":"Canada, Find a Grave Index, 1600s-Current\nhttps://findagrave.com/memorial/111/example"}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n4","gramps_id":"N4","type":"General","text":{"string":"HTTPS://www.familysearch.org/ark:/61903/1:1:OTHER-123"}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n5","gramps_id":"N5","private":true,"type":"General","text":{"string":"Private evidence"}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n6","gramps_id":"N6","type":"General","text":{"string":"Link","tags":[{"name":"link","value":"https://www.familysearch.org/ark:/61903/1:1:HIDDEN-123","ranges":[[0,4]]}]}}`)
	seedLocatorCitation(t, fake, 1, "s2", "", "n3")
	seedLocatorCitation(t, fake, 2, "s1", "", "n1", "n4")
	seedLocatorCitation(t, fake, 3, "s1", "", "n1", "n5")
	seedLocatorCitation(t, fake, 4, "s1", "", "n1", "n6")
	seedLocatorCitation(t, fake, 5, "s3", "", "n1")
	seedLocatorCitation(t, fake, 6, "missing", "", "n1")
	seedLocatorCitation(t, fake, 7, "s1", "", "n2")
	path := filepath.Join(t.TempDir(), "locators.json")
	out, _, err := execute(t, "", append(base, "audit", "plan-locators", "--all", "--output", path)...)
	var result auditLocatorPlanResult
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.Findings != 7 || result.Eligible != 0 || result.Planned != 0 || result.Plan != "" {
		t.Fatalf("unexpected locator result: %s %v", out, err)
	}
	reasons := map[string]string{}
	for _, exception := range result.Exceptions {
		reasons[exception.Citation.GrampsID] = exception.Reason
	}
	if !reflect.DeepEqual(reasons, map[string]string{
		"C01": "source text heading does not establish the collection", "C02": "competing URLs or identifiers",
		"C03": "private linked note needs review", "C04": "competing URLs or identifiers", "C05": "private source needs review",
		"C06": "linked source or title missing", "C07": "no record URL in linked notes",
	}) {
		t.Fatal(reasons)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("no-candidate run should leave the output path absent", err)
	}
}

func TestAuditPlanLocatorsUsesGeneanetProfileKeys(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	const title = "Geneanet Community Trees Index"
	const profile = "https://gw.geneanet.org/sample-tree?p=alex&n=example+name&oc=003"
	fake.Seed(t, "sources", resource.Object{"handle": "s1", "gramps_id": "S1", "title": title})
	fake.Seed(t, "sources", resource.Object{"handle": "s2", "gramps_id": "S2", "title": "Different collection"})
	for i, witness := range []struct{ heading, urls string }{
		{title, profile},
		{title, "https://gw.geneanet.org/sample-tree"},
		{title, "https://gw.geneanet.org/sample-tree?p=alex&p=another&n=example"},
		{title, profile + "\nhttps://gw.geneanet.org/sample-tree?n=example+name&p=alex&oc=4"},
		{"Different collection", profile},
		{title, "https://gw.geneanet.org/sample-tree?n=example&p=a."},
		{title, "https://gw.geneanet.org/sample-tree?n=example&oc=&p=alix"},
		{title, "https://gw.geneanet.org/sample-tree?n=example&oc=unknown&p=alix"},
	} {
		id := i + 1
		note := fmt.Sprintf("geneanet%d", id)
		fake.Seed(t, "notes", resource.Object{
			"handle": note, "gramps_id": fmt.Sprintf("N%d", id), "type": "Source text",
			"text": resource.Object{"string": witness.heading + "\n" + witness.urls},
		})
		source := "s1"
		if witness.heading != title {
			source = "s2"
		}
		seedLocatorCitation(t, fake, id, source, "", note)
	}
	path := filepath.Join(t.TempDir(), "geneanet-locators.json")
	out, _, err := execute(t, "", append(base, "audit", "plan-locators", "--all", "--output", path)...)
	var result auditLocatorPlanResult
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.Findings != 8 || result.Planned != 3 || len(result.Exceptions) != 5 {
		t.Fatal(out, err)
	}
	if result.Proposals[0].Page != "Geneanet tree profile https://gw.geneanet.org/sample-tree?n=example+name&oc=3&p=alex" || result.Proposals[0].URL != profile ||
		result.Proposals[1].Page != "Geneanet tree profile https://gw.geneanet.org/sample-tree?n=example&p=a." ||
		result.Proposals[2].Page != "Geneanet tree profile https://gw.geneanet.org/sample-tree?n=example&oc=&p=alix" {
		t.Fatal(result.Proposals)
	}
	reasons := map[string]string{}
	for _, exception := range result.Exceptions {
		reasons[exception.Citation.GrampsID] = exception.Reason
	}
	if !reflect.DeepEqual(reasons, map[string]string{
		"C02": "other URL without supported record ID", "C03": "other URL without supported record ID",
		"C04": "competing URLs or identifiers", "C05": "source text heading does not establish the collection",
		"C08": "other URL without supported record ID",
	}) {
		t.Fatal(reasons)
	}
	if changed := mutations(fake.Requests()); len(changed) != 0 {
		t.Fatal(changed)
	}
}

func TestAuditPlanLocatorsUsesProfileSites(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	want := []string{
		"FamilySearch Family Tree profile TEST-123", "WikiTree profile Example-12", "WeRelate profile Alex_Example_(3)",
	}
	for i, link := range []string{
		"https://www.familysearch.org/en/tree/person/details/TEST-123", "https://www.wikitree.com/wiki/Example-12.", "https://www.werelate.org/wiki/Person:Alex_Example_(3)",
	} {
		id := i + 1
		handle, title := fmt.Sprintf("profile%d", id), fmt.Sprintf("Sample profile site %d", id)
		fake.Seed(t, "sources", resource.Object{"handle": handle, "gramps_id": fmt.Sprintf("S%d", id), "title": title})
		fake.Seed(t, "notes", resource.Object{"handle": handle, "gramps_id": fmt.Sprintf("N%d", id), "type": "Source text", "text": resource.Object{"string": title + "\n" + link}})
		seedLocatorCitation(t, fake, id, handle, "", handle)
		path := filepath.Join(t.TempDir(), "profile-locators.json")
		out, _, err := execute(t, "", append(slices.Clone(base), "audit", "plan-locators", "--source", fmt.Sprintf("S%d", id), "--output", path)...)
		var result auditLocatorPlanResult
		if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.Planned != 1 || result.Proposals[0].Page != want[i] {
			t.Fatal(link, out, err)
		}
	}
}

func TestAuditPlanLocatorsRejectsChangedSnapshots(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, collection, changed, error string
	}{
		{"other linked note", "notes", `{"handle":"n2","gramps_id":"N2","type":"General","text":{"string":"https://familysearch.org/pal:/MM9.1.1/OTHER-001"}}`, "linked evidence N2 changed"},
		{"source title", "sources", `{"handle":"s1","gramps_id":"S1","title":"Another collection"}`, "linked evidence S1 changed"},
		{"citation page", "citations", `{"handle":"citation01","gramps_id":"C01","source_handle":"s1","page":"Entry 17","note_list":["n2","n1"]}`, "citation C01 changed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake, base := auditServer(t, false)
			seedLocatorWitness(t, fake)
			seedLocatorCitation(t, fake, 1, "s1", "", "n2", "n1")
			var boundaries atomic.Int32
			var changed atomic.Bool
			fake.Override("GET /api/transactions/history/{$}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				boundaries.Add(1)
				next(w, r)
			})
			fake.Override("GET /api/users/-/{$}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if boundaries.Load() >= 2 && !changed.Swap(true) {
					fake.SeedJSON(t, test.collection, test.changed)
				}
				next(w, r)
			})
			path := filepath.Join(t.TempDir(), "locators.json")
			out, _, err := execute(t, "", append(base, "audit", "plan-locators", "--source", "S1", "--output", path)...)
			if !changed.Load() || err == nil || !strings.Contains(err.Error(), test.error) || ExitCode(err) != ExitConflict || out != "" {
				t.Fatal("changed snapshots must fail preparation", changed.Load(), out, err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("stale review should leave the output path absent", err)
			}
		})
	}
}

func TestAuditPlanLocatorsRejectsInvalidArgumentsOffline(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, args := range [][]string{{"--all"}, {"--output", "-", "--all"}, {"--output", "plan.json"}, {"--all", "--output", "plan.json", "--batch-size", "26"}} {
		if _, _, err := execute(t, "", append([]string{"audit", "plan-locators"}, args...)...); err == nil || strings.Contains(err.Error(), "login session") {
			t.Fatal("invalid arguments must be rejected before authentication", args, err)
		}
	}
}
