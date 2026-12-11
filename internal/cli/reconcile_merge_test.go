package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func seedPersonConsolidation(t *testing.T, fake *grampsfake.Server) {
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","page":"entry 4"}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Anna"},"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1,"family_list":[],"note_list":[]}`)
	fake.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","primary_name":{"first_name":"Anna"},"event_ref_list":[{"ref":"e1","role":"Primary","private":true,"note_list":[],"attribute_list":[{"type":"Age","value":"0","citation_list":["c1"]}],"future":"keep"}],"birth_ref_index":0,"death_ref_index":-1,"family_list":["f1"],"note_list":[],"future":"other"}`)
	fake.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","father_handle":"p2","child_ref_list":[],"future":"keep"}`)
}

const personConsolidation = `{"operations":[
	{"type":"event","ref":"E1","transfer":{"from":"person:I2","to":"person:I1","primary":"birth","clear_primary":true}},
	{"type":"person","merge":{"survivor":"I1","other":"I2"%s}}
]}`

func TestReconciliationTransfersEventReferenceThenMergesPerson(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedPersonConsolidation(t, fake)
	posts := nativeMerges(t, fake, nil)
	file := filepath.Join(t.TempDir(), "plan.json")
	if _, _, err := execute(t, fmt.Sprintf(personConsolidation, ""), append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err == nil || !strings.Contains(err.Error(), "--accept-discard future") {
		t.Fatal("unreviewed discard was accepted", err)
	}
	withKeys := strings.Replace(personConsolidation, `"operations":[`, `"operations":[{"type":"person","key":"kept","ref":"I1"},{"type":"person","key":"removed","ref":"I2"},`, 1)
	out, _, err := execute(t, fmt.Sprintf(withKeys, `,"accept_discard":["future"]`), append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...)
	if err != nil || !strings.Contains(out, `"merge":1,"type":"person","survivor":"I1","survivor_handle":"p1","other":"I2","other_handle":"p2","accepted_discards":["future"]`) || !strings.Contains(out, `"record_changes":5`) {
		t.Fatal("merge review missing from preview", out, err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Steps) != 2 || len(plan.Merges) != 1 || len(mutations(fake.Requests())) != 0 {
		t.Fatal("transfer and merge were not planned", plan, err)
	}
	out, diagnostics, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...)
	if err != nil || posts.Load() != 1 || !strings.Contains(out, `"outcome":"deleted"`) {
		t.Fatal(out, diagnostics, err)
	}
	survivor := fake.Record(resource.People, "p1")
	refs := resource.List(survivor["event_ref_list"])
	if fake.Record(resource.People, "p2") != nil || len(refs) != 1 || refs[0]["private"] != true || refs[0].Str("future") != "keep" || !strings.Contains(fmt.Sprint(refs[0]["attribute_list"]), "c1") || survivor.Str("birth_ref_index") != "0" {
		t.Fatal("event reference was not transferred completely", survivor)
	}
	if family := fake.Record(resource.Families, "f1"); family.Str("father_handle") != "p1" || family.Str("future") != "keep" || fmt.Sprint(survivor["family_list"]) != "[f1]" {
		t.Fatal("family membership was not redirected reciprocally", family, survivor)
	}
	status := executeImport(t, base, "reconcile", "status", file)
	if status["complete"] != true || status.Str("merges_completed") != "1" {
		t.Fatal("merge progress was not saved", status)
	}
	if results := status.Obj("results"); results.Obj("kept").Str("gramps_id") != "I1" || results["removed"] != nil {
		t.Fatal("status should report the kept person and omit the removed person", results)
	}
	check := executeImport(t, base, "reconcile", "check", file)
	if check["ready"] != true || resource.List(check["merges"])[0].Str("state") != "completed" {
		t.Fatal("completed merge was not checked", check)
	}
}

func TestReconciliationMergeRecoveryOnlyVerifies(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name, state      string
		committed, stale bool
	}{
		{name: "both candidates still exist", state: "uncertain"},
		{name: "the removed handle is still referenced", state: "uncertain", committed: true, stale: true},
		{name: "the original merge is verified", state: "applied", committed: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fake, base := recordServer(t)
			seedPersonConsolidation(t, fake)
			var lost atomic.Bool
			lost.Store(true)
			nativeMerges(t, fake, func(_, _, _ string, done bool) bool { return done == scenario.committed && lost.Swap(false) })
			file := filepath.Join(t.TempDir(), "plan.json")
			input := fmt.Sprintf(personConsolidation, `,"accept_discard":["future"]`)
			if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
				t.Fatal(err)
			}
			if out, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err == nil || !strings.Contains(out, `"outcome":"uncertain"`) {
				t.Fatal("lost merge response was not uncertain", out, err)
			}
			if scenario.stale {
				fake.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","father_handle":"p2","child_ref_list":[]}`)
			}
			checkAndResumeSavedMerge(t, fake, base, file, scenario.state)
		})
	}
}

func checkAndResumeSavedMerge(t *testing.T, fake *grampsfake.Server, base []string, file, state string) {
	t.Helper()
	pending, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	writes := len(mutations(fake.Requests()))
	verified := state == "applied"
	out, _, err := execute(t, "", append(base, "reconcile", "check", file)...)
	var check resource.Object
	if decodeErr := jsoninput.Decode([]byte(out), &check); decodeErr != nil {
		t.Fatal(out, decodeErr)
	}
	merges := resource.List(check["merges"])
	if (err == nil) != verified || check["ready"] != verified || len(merges) != 1 || merges[0].Str("state") != state || merges[0].Obj("into").Str("handle") != "p1" || (merges[0]["recovery"] == nil) != verified {
		t.Fatal("pending merge check did not report readback", out, err)
	}
	if saved, err := os.ReadFile(file); err != nil || !bytes.Equal(saved, pending) {
		t.Fatal("check changed pending merge evidence", err)
	}
	out, _, err = execute(t, "", append(base, "reconcile", "apply", file)...)
	if (err == nil) != verified || len(mutations(fake.Requests())) != writes {
		t.Fatal("resume did not verify the original merge without writes", out, err)
	}
	if !verified {
		if ExitCode(err) != ExitUncertain || !strings.Contains(out, `"outcome":"uncertain"`) || !strings.Contains(out, "people get p1") || !strings.Contains(out, "to verify the pending merge") {
			t.Fatal("resume lost the uncertain result or recovery instructions", out, err)
		}
		if saved, err := os.ReadFile(file); err != nil || !bytes.Equal(saved, pending) {
			t.Fatal("resume changed unresolved merge evidence", err)
		}
		return
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || plan.MergesCompleted != 1 || plan.Merges[0].Pending != nil || plan.Merges[0].Outcome == nil || !plan.Merges[0].Outcome.Verified {
		t.Fatal("verified merge was not checkpointed", plan.Merges, err)
	}
}

func TestReconciliationRejectsUnsafeMergeComposition(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedPersonConsolidation(t, fake)
	fake.SeedJSON(t, "people", `{"handle":"p3","gramps_id":"I3","primary_name":{"first_name":"Anna"},"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1}`)
	for _, test := range []struct{ operations, want string }{
		{`{"type":"person","merge":{"survivor":"I1","other":"I3"}},{"type":"person","merge":{"survivor":"I3","other":"I2","accept_discard":["future"]}}`, "removed by an earlier merge"},
		{`{"type":"person","merge":{"survivor":"I1","other":"I3"}},{"type":"person","merge":{"survivor":"I2","other":"I1"}}`, "consolidate one person per plan"},
		{`{"type":"person","key":"new","input":{"primary_name":{"first_name":"Anna"}}},{"type":"person","merge":{"survivor":"I1","other":"$new"}}`, "created by this plan"},
		{`{"type":"event","ref":"E1","transfer":{"from":"person:I1","to":"person:I3"}}`, "no matching reference"},
		{`{"type":"event","ref":"E1","transfer":{"from":"person:I2","to":"person:I1"}}`, "clears birth_ref_index"},
		{`{"type":"event","ref":"E1","input":{"description":"x"},"transfer":{"from":"person:I2","to":"person:I1"}}`, "cannot combine"},
	} {
		input := `{"operations":[` + test.operations + `]}`
		if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", filepath.Join(t.TempDir(), "plan.json"))...); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v, want %s", test.operations, err, test.want)
		}
	}
}

// seedMergedPeople seeds duplicate people without vital selections, whose
// only incoming record is F1.
func seedMergedPeople(t *testing.T, fake *grampsfake.Server) {
	t.Helper()
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Anna"},"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1,"family_list":[],"parent_family_list":[],"note_list":[]}`)
	fake.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","primary_name":{"first_name":"Anna"},"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1,"family_list":["f1"],"parent_family_list":[],"note_list":[]}`)
	fake.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","father_handle":"p2","mother_handle":"","child_ref_list":[]}`)
}

func TestReconciliationMergeCountsPlannedFamilyLinks(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedMergedPeople(t, fake)
	fake.SeedJSON(t, "families", `{"handle":"f2","gramps_id":"F2","father_handle":"","mother_handle":"","child_ref_list":[]}`)
	posts := nativeMerges(t, fake, nil)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"family","ref":"F2","family":{"children":[{"ref":"I2","frel":"Birth","mrel":"Birth"}]}},{"type":"person","merge":{"survivor":"I1","other":"I2"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	// The survivor, the removed person, F1 and the planned family F2.
	if plan, err := reconcile.Load(t.Context(), file); err != nil || len(plan.Merges) != 1 || plan.Merges[0].RecordChanges != 4 {
		t.Fatal("planned family link was not counted", plan.Merges, err)
	}
	if out, diagnostics, err := execute(t, "", append(base, "reconcile", "apply", file)...); err != nil || posts.Load() != 1 {
		t.Fatal(out, diagnostics, err)
	}
	if family := fake.Record(resource.Families, "f2"); fake.Record(resource.People, "p2") != nil || !strings.Contains(fmt.Sprint(family["child_ref_list"]), "ref:p1") {
		t.Fatal("linked person was not merged", family)
	}
}

func TestReconciliationRefusesAMergeThatNowChangesMoreRecords(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedMergedPeople(t, fake)
	posts := nativeMerges(t, fake, nil)
	file := filepath.Join(t.TempDir(), "plan.json")
	if _, _, err := execute(t, `{"operations":[{"type":"person","merge":{"survivor":"I1","other":"I2"}}]}`, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	// A family that now references the removed person is committed too.
	fake.SeedJSON(t, "families", `{"handle":"f2","gramps_id":"F2","father_handle":"","mother_handle":"","child_ref_list":[{"ref":"p2"}]}`)
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file)...); err == nil || !strings.Contains(err.Error(), "now changes 4 records, more than the reviewed 3") || posts.Load() != 0 {
		t.Fatal("a merge that now changes more records was sent", err)
	}
}

func TestReconciliationMergeCountsRecordsRedirectedByEarlierMerges(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, handle := range []string{"pl1", "pl2", "pl3"} {
		fake.SeedJSON(t, "places", fmt.Sprintf(`{"handle":%q,"gramps_id":"P%s","title":"Town","name":{"value":"Town %s"}}`, handle, handle[2:], handle[2:]))
	}
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Residence","place":"pl2"}`)
	fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Residence","place":"pl3"}`)
	posts := nativeMerges(t, fake, nil)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"place","merge":{"survivor":"P1","other":"P2"}},{"type":"place","merge":{"survivor":"P3","other":"P1"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	// E1 references P2 before the plan and P1 when the second merge runs;
	// E2 references only the second survivor, which no merge commits.
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Merges) != 2 || plan.Merges[0].RecordChanges != 3 || plan.Merges[1].RecordChanges != 3 {
		t.Fatal("redirected event was not counted", plan.Merges, err)
	}
	if out, diagnostics, err := execute(t, "", append(base, "reconcile", "apply", file)...); err != nil || posts.Load() != 2 {
		t.Fatal(out, diagnostics, err)
	}
	if fake.Record(resource.Places, "pl1") != nil || fake.Record(resource.Places, "pl2") != nil || fake.Record(resource.Events, "e1").Str("place") != "pl3" {
		t.Fatal("places were not merged into one survivor")
	}
}

func TestReconciliationSendsTheMergeSavedAsPendingAfterRechecking(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedMergedPeople(t, fake)
	file := filepath.Join(t.TempDir(), "plan.json")
	// The plan file read when the merge arrives holds the review apply saved
	// as pending before sending it.
	var pending atomic.Pointer[planmodel.MergePlan]
	posts := nativeMerges(t, fake, func(_, _, _ string, committed bool) bool {
		if !committed {
			plan, err := reconcile.Load(t.Context(), file)
			if err != nil || len(plan.Merges) != 1 || plan.Merges[0].Pending == nil {
				t.Error("merge sent without its saved pending review", plan.Merges, err)
			} else {
				pending.Store(plan.Merges[0].Pending)
			}
		}
		return false
	})
	if _, _, err := execute(t, `{"operations":[{"type":"person","merge":{"survivor":"I1","other":"I2"}}]}`, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	start := len(fake.Requests())
	if out, diagnostics, err := execute(t, "", append(base, "reconcile", "apply", file)...); err != nil || posts.Load() != 1 {
		t.Fatal(out, diagnostics, err)
	}
	requests := fake.Requests()[start:]
	sent := slices.IndexFunc(requests, func(r grampsfake.Request) bool { return r.Method == "POST" })
	saved := pending.Load()
	if sent < 0 || saved == nil || requests[sent].Path != "/api/people/p1/merge/p2" || saved.Survivor.Str("handle") != "p1" || saved.Other.Str("handle") != "p2" {
		t.Fatal("the merge sent is not the one saved as pending", requests, saved)
	}
	if body, err := resource.Encode(saved.Arguments); err != nil || !bytes.Equal(body, requests[sent].Body) {
		t.Fatalf("merge body %s differs from the pending review's arguments %s: %v", requests[sent].Body, body, err)
	}
	// Both reviews read the backlinks: one before saving the intent and one
	// after the checkpoint just before dispatch.
	prepared := 0
	for _, r := range requests[:sent] {
		if r.Method == "GET" && r.Path == "/api/people/p2" && r.Query.Get("backlinks") == "true" {
			prepared++
		}
	}
	if prepared != 2 {
		t.Fatalf("apply prepared the merge %d times before sending it", prepared)
	}
}
