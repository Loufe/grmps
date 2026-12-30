package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestCanceledEventCheckpointsRelatedEffectsAndResumes(t *testing.T) {
	fake := grampsfake.New(t)
	before := resource.Object{"handle": "e", "gramps_id": "E1", "change": json.Number("1"), "type": "Birth"}
	after, _ := resource.Clone(before)
	after["type"], after["change"] = "Residence", json.Number("2")
	person := resource.Object{"handle": "p", "gramps_id": "I1", "change": json.Number("1"), "birth_ref_index": json.Number("0"), "future": "synthetic"}
	updated, _ := resource.Clone(person)
	updated["birth_ref_index"], updated["change"] = json.Number("-1"), json.Number("2")
	fake.Seed(t, "events", before)
	fake.Seed(t, "people", person)
	var writes atomic.Int32
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/events/e" {
			writes.Add(1)
			fake.Seed(t, "events", after)
			fake.Seed(t, "people", updated)
			testcheck.Check(t).Error(json.NewEncoder(w).Encode([]resource.Object{grampsfake.Transaction(resource.Events, before, after), grampsfake.Transaction(resource.People, person, updated)}))
			return
		}
		next(w, r)
	})
	grampsWriter := fake.Writer()
	client := grampsWriter.Client()
	plan := planmodel.Reconciliation{
		Server: client.BaseURL(), Tree: "fake-tree", Results: map[string]planmodel.ResultReference{},
		Guards: []resource.RecordSnapshot{{Type: resource.People, Record: person}},
		Steps: []planmodel.SavedStep{
			{RecordChanges: 2, Type: resource.Events, Before: before, After: after},
			{Type: resource.Notes, After: resource.Object{"handle": "n", "type": "General", "text": resource.Object{"string": "later evidence"}}},
		},
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = observe.With(ctx, func(event observe.Event) {
		if event.Kind == "timing" && event.Message == "record_write" {
			cancel()
		}
	})
	_, _, err := loadAndApply(ctx, grampsWriter, path, ApplyOptions{BatchSize: 1})
	if !errors.Is(err, context.Canceled) || writes.Load() != 1 || len(fake.Records(resource.Notes)) != 0 {
		t.Fatal("cancellation did not stop subsequent writes", err)
	}
	saved, err := Load(t.Context(), path)
	if err != nil || saved.Completed != 1 || len(saved.NativeEffects) != 2 || saved.Guards[0].Record.Str("birth_ref_index") != "-1" || saved.Guards[0].Record.Str("future") != "synthetic" {
		t.Fatal("verified effects or updated guards were not saved", saved, err)
	}
	if _, _, err := loadAndApply(t.Context(), grampsWriter, path, ApplyOptions{BatchSize: 1}); err != nil || writes.Load() != 1 || len(fake.Records(resource.Notes)) != 1 {
		t.Fatal("resume repeated the event or retained a stale person guard", err)
	}
}

func TestCanceledCreateSavesItsPendingWriteAndResumeResolvesIt(t *testing.T) {
	fake := grampsfake.New(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/notes/" {
			next(httptest.NewRecorder(), r)
			cancel()
			<-r.Context().Done()
			return
		}
		next(w, r)
	})
	grampsWriter := fake.Writer()
	client := grampsWriter.Client()
	plan, err := Prepare(t.Context(), client, []planmodel.Operation{{Type: "note", Input: resource.Object{"type": "General", "text": resource.Object{"string": "synthetic evidence"}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	// An interrupted command does not read to resolve the lost response.
	_, outcome, err := loadAndApply(ctx, grampsWriter, path, ApplyOptions{BatchSize: 1})
	if !errors.Is(err, context.Canceled) || outcome.Outcome != "uncertain" || len(fake.Records(resource.Notes)) != 1 {
		t.Fatal("test did not interrupt a committed create", outcome, err)
	}
	saved, err := Load(t.Context(), path)
	if err != nil || saved.Completed != 0 || saved.Pending == nil || saved.Pending.Target != (planmodel.PendingTarget{Phase: planmodel.PendingRecords, Type: resource.Notes, Handle: plan.Steps[0].After.Str("handle")}) {
		t.Fatal("pending write was not saved", saved, err)
	}
	if _, _, err := loadAndApply(t.Context(), grampsWriter, path, ApplyOptions{BatchSize: 1}); err != nil || len(fake.Records(resource.Notes)) != 1 {
		t.Fatal("resume repeated the committed creation", err)
	}
	saved, err = Load(t.Context(), path)
	if err != nil || saved.Completed != 1 || saved.Pending != nil || saved.Steps[0].Stored.Str("handle") != plan.Steps[0].After.Str("handle") || saved.NativeDiffComplete == nil || *saved.NativeDiffComplete {
		t.Fatal("resumed create was not saved as completed with an incomplete diff", saved, err)
	}
	report, err := VerifyEvidence(t.Context(), client, saved, path, true)
	if err != nil || !report.Verified || report.NativeDiffComplete || report.Checks["stored_records"] != 1 {
		t.Fatal("could not verify a recovered record independently of the lost receipt", report, err)
	}
	current := fake.Record(resource.Notes, saved.Steps[0].Stored.Str("handle"))
	current.Obj("text")["string"] = "changed later"
	fake.Seed(t, "notes", current)
	if report, err := VerifyEvidence(t.Context(), client, saved, path, false); err == nil || report.Verified || len(report.Findings) == 0 {
		t.Fatal("verification missed later change to a recovered record", report, err)
	}
	saved.NativeEffects = append(saved.NativeEffects, planmodel.RecordEffect{Type: resource.Notes, Handle: "unread", Unknown: true, After: resource.Object{"handle": "unread"}})
	if _, err := verificationSnapshots(saved); err == nil {
		t.Fatal("unknown effect outside the readback was accepted")
	}
}

func TestCanceledFamilyCheckpointsVerifiedExecution(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","family_list":[]}`)
	father := "I1"
	plan, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{{Type: "family", Key: "family", Family: &planmodel.FamilyInput{Father: &father}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = observe.With(ctx, func(event observe.Event) {
		if event.Kind == "progress" && event.Message == "Step 1/1 stored" {
			cancel()
		}
	})
	result, _, err := loadAndApply(ctx, fake.Writer(), path, ApplyOptions{BatchSize: 1})
	if err != nil || ctx.Err() == nil || result.FamiliesCompleted != 1 {
		t.Fatal("verified family did not finish its checkpoint", result, err)
	}
	saved, err := Load(t.Context(), path)
	if err != nil || saved.FamiliesCompleted != 1 || !slices.Contains(fake.Record(resource.People, "p")["family_list"].([]any), any(plan.Results["family"].Handle)) {
		t.Fatal("family progress or reciprocal links were lost", saved, err)
	}
	if _, _, err := loadAndApply(t.Context(), fake.Writer(), path, ApplyOptions{BatchSize: 1}); err != nil || len(fake.Records(resource.Families)) != 1 {
		t.Fatal("verified family could not resume", err)
	}
}

func TestCheckpointSurvivesCancellationWhileIntentSaveStops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	plan := planmodel.Reconciliation{Server: "http://example.invalid/api/", Tree: "original", Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}}
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	plan.Tree = "updated"
	if err := saveReconciliation(ctx, path, plan, planFiles{}); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-dispatch save ignored cancellation", err)
	}
	if err := checkpointReconciliation(ctx, path, plan, planFiles{}); err != nil {
		t.Fatal("cleanup checkpoint used the canceled context", err)
	}
	saved, err := Load(t.Context(), path)
	if err != nil || saved.Tree != "updated" {
		t.Fatal("cleanup checkpoint was not durable", saved, err)
	}
}
