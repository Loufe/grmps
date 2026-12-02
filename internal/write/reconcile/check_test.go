package reconcile

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestCheckReconciliationBatchesNewHandlesAndReadsCollisionsFresh(t *testing.T) {
	fake := grampsfake.New(t)
	ctx := context.Background()
	operations := []planmodel.Operation{}
	for i := range 130 {
		operations = append(operations, planmodel.Operation{Type: "source", Key: fmt.Sprintf("source-%d", i), Input: resource.Object{"title": fmt.Sprintf("Register %d", i)}})
	}
	plan, err := Prepare(ctx, fake.Client(), operations)
	if err != nil {
		t.Fatal(err)
	}
	original, err := resource.Encode(plan)
	if err != nil {
		t.Fatal(err)
	}
	start := len(fake.Requests())
	checked, conflicts, err := Check(ctx, fake.Client(), plan)
	if err != nil || len(conflicts) != 0 || !checked.Ready || !checked.Complete || len(checked.Steps) != 130 {
		t.Fatal("initial check did not finish ready", err)
	}
	assertCheckRequests(t, fake.Requests()[start:], 3, 0)
	conflicting, err := resource.Clone(plan.Steps[64].After)
	if err != nil {
		t.Fatal(err)
	}
	conflicting["title"] = "Intervening creation"
	fake.Seed(t, "sources", conflicting, plan.Steps[129].After)
	start = len(fake.Requests())
	checked, conflicts, err = Check(ctx, fake.Client(), plan)
	if err != nil || len(conflicts) != 1 || checked.Ready || !checked.Complete || !strings.Contains(conflicts[0].Error(), "already exists") {
		t.Fatal("creation collision was missed", checked, err)
	}
	steps := checked.Steps
	if len(steps) != 130 || steps[0].State != "ready" || steps[64].State != "conflict" || steps[129].State != "applied" {
		t.Fatal("batched check lost per-step states", steps)
	}
	assertCheckRequests(t, fake.Requests()[start:], 3, 0)
	after, err := resource.Encode(plan)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatal("read-only check changed caller plan", err)
	}
}

func completedSources(t *testing.T, fake *grampsfake.Server, client *gramps.Client) planmodel.Reconciliation {
	t.Helper()
	operations := []planmodel.Operation{}
	for i := range 131 {
		operations = append(operations, planmodel.Operation{Type: "source", Key: fmt.Sprintf("source-%d", i), Input: resource.Object{"title": fmt.Sprintf("Register %d", i)}})
	}
	plan, err := Prepare(t.Context(), client, operations)
	if err != nil {
		t.Fatal(err)
	}
	for i, step := range plan.Steps {
		stored, err := resource.Clone(step.After)
		if err != nil {
			t.Fatal(err)
		}
		stored["gramps_id"] = fmt.Sprintf("S%04d", i+1)
		stored["future"] = resource.Object{"flags": []any{true, false}}
		fake.Seed(t, "sources", stored)
		if i < 130 {
			plan.Steps[i].Stored = fake.Record(resource.Sources, stored.Str("handle"))
		}
	}
	plan.Completed = 130
	return plan
}

func TestSavedChecksReadOnlyPendingRecordsAndKeepConflictStates(t *testing.T) {
	for _, mode := range []string{"recovered", "update conflict"} {
		t.Run(mode, func(t *testing.T) {
			fake := grampsfake.New(t)
			client := fake.Client()
			plan := completedSources(t, fake, client)
			if mode == "update conflict" {
				step := &plan.Steps[130]
				step.Before = fake.Record(resource.Sources, step.After.Str("handle"))
				step.After, _ = resource.Clone(step.Before)
				step.After["title"] = "Planned update"
				changed, _ := resource.Clone(step.Before)
				changed["title"] = "Intervening update"
				fake.Seed(t, "sources", changed)
			}
			start := len(fake.Requests())
			checked, conflicts, err := Check(t.Context(), client, plan)
			steps := checked.Steps
			if err != nil || !checked.Complete || len(steps) != 131 || steps[64].State != "completed" {
				t.Fatal("check lost per-record results", checked, err)
			}
			if mode == "recovered" {
				if len(conflicts) != 0 || !checked.Ready || steps[130].State != "applied" {
					t.Fatal("recovered record was not reported applied", checked, err)
				}
			} else if len(conflicts) != 1 || checked.Ready || steps[130].State != "conflict" {
				t.Fatal("full-record conflict was missed", checked, conflicts)
			}
			assertCheckRequests(t, fake.Requests()[start:], 1, 0)
		})
	}
}

func TestResumeRecoversPendingWriteWithoutRereadingCompletedSteps(t *testing.T) {
	fake := grampsfake.New(t)
	grampsWriter := fake.Writer()
	client := grampsWriter.Client()
	plan := completedSources(t, fake, client)
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	start := len(fake.Requests())
	applied, _, err := loadAndApply(t.Context(), grampsWriter, path, ApplyOptions{BatchSize: 1})
	if err != nil || applied.Completed != 131 || applied.Steps[130].Stored.Str("gramps_id") == "" {
		t.Fatal("resume failed to recover the committed write", applied.Completed, err)
	}
	assertCheckRequests(t, fake.Requests()[start:], 1, 1)
	saved, err := Load(t.Context(), path)
	if err != nil || saved.Completed != applied.Completed {
		t.Fatal("saved recovery progress differs", err)
	}
}

func assertCheckRequests(t *testing.T, requests []grampsfake.Request, wantBatches, wantRecords int) {
	t.Helper()
	batches, records := 0, 0
	for _, request := range requests {
		if request.Method != "GET" {
			t.Fatal("check wrote records", request)
		}
		if request.Path == "/api/sources/" {
			batches++
		} else if strings.HasPrefix(request.Path, "/api/sources/") {
			records++
		}
	}
	if batches != wantBatches || records != wantRecords {
		t.Fatalf("check used %d batch and %d record reads, want %d and %d", batches, records, wantBatches, wantRecords)
	}
}

func TestGuardBatchesRetainMissingAndUnknownFieldConflicts(t *testing.T) {
	fake := grampsfake.New(t)
	guards := []resource.RecordSnapshot{}
	for i := range 130 {
		record := resource.Object{"handle": fmt.Sprintf("note-%d", i), "custom": resource.Object{"value": "original"}}
		guards = append(guards, resource.RecordSnapshot{Type: resource.Notes, Record: record})
		if i != 65 {
			fake.Seed(t, "notes", record)
		}
	}
	fake.Seed(t, "notes", resource.Object{"handle": "note-129", "custom": resource.Object{"value": "edited"}})
	checks, conflicts, err := checkReconciliationGuards(t.Context(), fake.Client(), guards)
	if err != nil || len(conflicts) != 2 || len(checks) != 130 || checks[65].State != "conflict" || !strings.Contains(checks[65].Message, "missing") || checks[129].State != "conflict" || !strings.Contains(checks[129].Message, "custom › value") {
		t.Fatal("missing or intervening edits lost during batched guard check", checks, err)
	}
	requests := fake.Requests()
	if len(requests) != 4 {
		t.Fatal("guards were not batched with one missing-record confirmation", requests)
	}
	for _, request := range requests {
		if request.Method != "GET" || request.Query.Get("keys") != "" || len(strings.Split(request.Query.Get("handles"), ",")) > 64 {
			t.Fatal("guard check wrote, projected or used an unbounded batch", request)
		}
	}
}

func TestReconciliationCheckReturnsReportForInvalidSnapshot(t *testing.T) {
	plan := planmodel.Reconciliation{Steps: []planmodel.SavedStep{{Type: resource.Notes, After: resource.Object{"invalid": make(chan int)}}}}
	report, _, err := Check(t.Context(), nil, plan)
	if err == nil || report.Ready || report.Complete {
		t.Fatal("invalid plan lost its partial report", report, err)
	}
}

func TestReconciliationCheckKeepsGuardConflictsWhenStepReadsFail(t *testing.T) {
	fake := grampsfake.New(t)
	client := fake.Client()
	plan, err := Prepare(t.Context(), client, []planmodel.Operation{{Type: "source", Key: "register", Input: resource.Object{"title": "Register"}}})
	if err != nil {
		t.Fatal(err)
	}
	plan.Guards = []resource.RecordSnapshot{{Type: resource.Notes, Record: resource.Object{"handle": "guard", "type": "Original"}}}
	fake.Seed(t, "notes", resource.Object{"handle": "guard", "type": "Changed"})
	fake.Override("GET /api/sources/", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		http.Error(w, "step read failed", http.StatusInternalServerError)
	})
	start := len(fake.Requests())
	report, conflicts, err := Check(t.Context(), client, plan)
	if err == nil || !strings.Contains(err.Error(), "step read failed") {
		t.Fatal("step read failure was lost", report, err)
	}
	if len(conflicts) != 1 || !strings.Contains(conflicts[0].Error(), "changed since preparation") {
		t.Fatal("earlier guard conflict was lost", conflicts)
	}
	guards := report.Guards
	if len(guards) != 1 || guards[0].State != "conflict" {
		t.Fatal("earlier guard report was lost", report)
	}
	steps := report.Steps
	if steps == nil || len(steps) != 0 || report.Ready || report.Complete {
		t.Fatal("failed check lost its partial report", report)
	}
	for _, request := range fake.Requests()[start:] {
		if request.Method != http.MethodGet {
			t.Fatal("check wrote records", request)
		}
	}
}

func TestReconciliationChecksLeaveTheCallerPlanUnchanged(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "people", `{"handle":"child","gramps_id":"I1","primary_name":{"first_name":"Child"},"family_list":[],"parent_family_list":[],"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1}`)
	fake.SeedJSON(t, "families", `{"handle":"family","gramps_id":"F1","father_handle":"","mother_handle":"","child_ref_list":[]}`)
	plan, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{{Type: "family", Ref: "F1", Family: &planmodel.FamilyInput{Children: []resource.Object{{"ref": "I1"}}}}})
	if err != nil || len(plan.Families) != 1 {
		t.Fatal("family link was not planned", plan.Families, err)
	}
	// The family write committed without saved progress, so checks replay its
	// reciprocal membership into the guarded child.
	fake.Seed(t, "families", plan.Families[0].After)
	child := fake.Record(resource.People, "child")
	child["parent_family_list"] = []any{"family"}
	fake.Seed(t, "people", child)
	original, err := resource.Encode(plan)
	if err != nil {
		t.Fatal(err)
	}
	checked, conflicts, err := Check(t.Context(), fake.Client(), plan)
	if err != nil || len(conflicts) != 0 || !checked.Ready || checked.Families[0].State != "applied" {
		t.Fatal("applied family was not checked", checked, err)
	}
	if after, err := resource.Encode(plan); err != nil || !bytes.Equal(original, after) {
		t.Fatal("family replay changed the caller plan", err)
	}
}
