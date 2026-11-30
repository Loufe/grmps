package reconcile

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestReconciliationWorkCountsNativeFamilyChangesAndCompletedWork(t *testing.T) {
	before := resource.Object{"father_handle": "old", "mother_handle": "unchanged", "child_ref_list": []any{map[string]any{"ref": "old-child"}}}
	after := resource.Object{"father_handle": "new", "mother_handle": "unchanged", "child_ref_list": []any{map[string]any{"ref": "new-child"}}}
	plan := planmodel.Reconciliation{
		Steps:     []planmodel.SavedStep{{Type: resource.Notes, After: resource.Object{"handle": "note"}}, {Type: resource.Families, After: resource.Object{"handle": "family"}}},
		Families:  []planmodel.SavedFamily{{Before: before, After: after}},
		Uploads:   []planmodel.SavedUpload{{MIME: "image/png"}, {MIME: "application/pdf"}},
		Completed: 2, FamiliesCompleted: 1,
	}
	work := plan.Work()
	if work != (planmodel.Work{RecordChanges: 9, ImageUploads: 1}) {
		t.Fatal("native reciprocal or completed changes were omitted", work)
	}
	if err := (planmodel.PlanLimits{MaxRecordChanges: 8}).Check(plan); err == nil {
		t.Fatal("record cap ignored reciprocal/completed writes")
	}
	if err := (planmodel.PlanLimits{MaxRecordChanges: 9, MaxImageUploads: 1}).Check(plan); err != nil {
		t.Fatal(err)
	}
	plan.Uploads = append(plan.Uploads, planmodel.SavedUpload{MIME: "image/jpeg", Verified: true})
	if err := (planmodel.PlanLimits{MaxImageUploads: 1}).Check(plan); err == nil {
		t.Fatal("completed image upload escaped its cap")
	}
	for _, count := range []int{-1, -10} {
		if err := (planmodel.PlanLimits{MaxRecordChanges: count}).Validate(); err == nil {
			t.Fatal("negative limit accepted")
		}
	}
}

func eventLimitPlan(t *testing.T) (*grampsfake.Server, planmodel.Reconciliation) {
	t.Helper()
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "events", `{"handle":"first","gramps_id":"E1","type":"Birth"}`)
	fake.SeedJSON(t, "events", `{"handle":"second","gramps_id":"E2","type":"Residence"}`)
	fake.SeedJSON(t, "people", `{"handle":"person","gramps_id":"I1","birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"first","role":"Primary"},{"ref":"second","role":"Primary"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"witness","gramps_id":"I2","birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"first","role":"Witness"}]}`)
	plan, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{
		{Type: "event", Ref: "E1", Input: resource.Object{"type": "Residence"}},
		{Type: "event", Ref: "E2", Input: resource.Object{"type": "Birth"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return fake, plan
}

func TestReconciliationEventBoundsSurviveCompletion(t *testing.T) {
	fake, plan := eventLimitPlan(t)
	if len(plan.Steps) != 2 || plan.Steps[0].RecordChanges != 3 || plan.Steps[1].RecordChanges != 2 {
		t.Fatal("event bounds omitted a person backlink", plan.Steps)
	}
	plan.Limits = planmodel.PlanLimits{MaxRecordChanges: 5}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	saved, err := Load(t.Context(), path)
	if err != nil || saved.Work() != (planmodel.Work{RecordChanges: 5}) {
		t.Fatal("saved event bounds were not retained", saved, err)
	}
	saved.Completed = len(saved.Steps)
	if saved.Work() != (planmodel.Work{RecordChanges: 5}) || (planmodel.PlanLimits{MaxRecordChanges: 4}).Check(saved) == nil {
		t.Fatal("completed event bounds escaped a tighter resume cap")
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("bounding wrote the tree", request)
		}
	}
}

func TestReconciliationLimitsRejectChangedBacklinksBeforeAnyWrite(t *testing.T) {
	fake, plan := eventLimitPlan(t)
	grampsWriter := eventScopeClient(t, fake)
	client := grampsWriter.Client()
	plan.Server = client.BaseURL()
	plan.Limits = planmodel.PlanLimits{MaxRecordChanges: 25}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	// A later witness raises the bound even though the limit still holds.
	fake.SeedJSON(t, "people", `{"handle":"later","gramps_id":"I3","birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"first","role":"Witness"}]}`)
	_, _, err := loadAndApply(t.Context(), grampsWriter, path, ApplyOptions{BatchSize: 1})
	var stale *fault.Error
	if !errors.As(err, &stale) || stale.Code != fault.StaleReviewCode || !strings.Contains(err.Error(), "more than the reviewed 3") {
		t.Fatal("expanded native scope accepted", err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("changed scope dispatched work", request)
		}
	}
}

func eventScopeToken(viewPrivate bool) string {
	permissions := `"EditObject"`
	if viewPrivate {
		permissions += `,"ViewPrivate"`
	}
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":[` + permissions + `]}`))
	return "e30." + claims + ".synthetic"
}

func eventScopeClient(t *testing.T, fake *grampsfake.Server) gramps.Writer {
	t.Helper()
	fake.AcceptTokens(eventScopeToken(true), eventScopeToken(false))
	return fake.WriterWith(gramps.Tokens{Access: eventScopeToken(true)})
}

func TestCappedEventBoundsRequireCompletePrivacyVisibility(t *testing.T) {
	for _, phase := range []string{"prepare", "resume"} {
		t.Run(phase, func(t *testing.T) {
			fake, plan := eventLimitPlan(t)
			grampsWriter := eventScopeClient(t, fake)
			client := grampsWriter.Client()
			plan.Server = client.BaseURL()
			limits := planmodel.PlanLimits{MaxRecordChanges: 5}
			if phase == "prepare" {
				err := SetLimits(t.Context(), fake.WriterWith(gramps.Tokens{Access: eventScopeToken(false)}).Client(), &plan, limits)
				var permission *gramps.PermissionError
				if !errors.As(err, &permission) || !strings.Contains(err.Error(), "ViewPrivate") {
					t.Fatal("filtered event bound was accepted", err)
				}
			} else {
				if err := SetLimits(t.Context(), client, &plan, limits); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(t.TempDir(), "plan.json")
				if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
					t.Fatal(err)
				}
				before, _ := os.ReadFile(path)
				var permission *gramps.PermissionError
				if _, _, err := loadAndApply(t.Context(), fake.WriterWith(gramps.Tokens{Access: eventScopeToken(false)}), path, ApplyOptions{BatchSize: 1}); !errors.As(err, &permission) || !strings.Contains(err.Error(), "ViewPrivate") {
					t.Fatal("resume trusted counts after permission changed", err)
				}
				after, _ := os.ReadFile(path)
				if string(before) != string(after) {
					t.Fatal("permission failure changed reviewed scope or saved progress")
				}
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("incomplete privacy scope dispatched a write", request)
				}
			}
		})
	}
}

func TestSavedEventBoundsMustMatchEventTypeEdits(t *testing.T) {
	for _, mode := range []string{"missing", "negative", "misplaced"} {
		t.Run(mode, func(t *testing.T) {
			_, plan := eventLimitPlan(t)
			switch mode {
			case "missing":
				plan.Steps[0].RecordChanges = 0
			case "negative":
				plan.Steps[0].RecordChanges = -1
			case "misplaced":
				plan.Steps = append(plan.Steps, planmodel.SavedStep{RecordChanges: 1, Type: resource.Notes, After: resource.Object{"handle": "note"}})
			}
			path := filepath.Join(t.TempDir(), "plan.json")
			if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(t.Context(), path); err == nil || !strings.Contains(err.Error(), "invalid event record-change bound") {
				t.Fatal("saved plan accepted an invalid event bound", err)
			}
		})
	}
}

func TestApplyLimitsIncludeCompletedPrefixAndPersistOnlyTighterCaps(t *testing.T) {
	fake := grampsfake.New(t)
	plan, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{
		{Type: "source", Input: resource.Object{"title": "First"}},
		{Type: "source", Input: resource.Object{"title": "Second"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	plan.Limits.MaxRecordChanges = 3
	plan.Completed, plan.Steps[0].Stored = 1, plan.Steps[0].After
	fake.Seed(t, "sources", plan.Steps[0].After)
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	requests := len(fake.Requests())
	if _, _, err := loadAndApply(t.Context(), fake.Writer(), path, ApplyOptions{BatchSize: 1, Limits: planmodel.PlanLimits{MaxRecordChanges: 1}}); err == nil || len(fake.Requests()) != requests {
		t.Fatal("resume budget counted only remaining work or contacted server", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("refused apply changed saved limits")
	}
	applied, _, err := loadAndApply(t.Context(), fake.Writer(), path, ApplyOptions{BatchSize: 1, Limits: planmodel.PlanLimits{MaxRecordChanges: 2}})
	if err != nil || applied.Limits.MaxRecordChanges != 2 || applied.Completed != 2 {
		t.Fatal("tighter cap did not survive successful execution", applied, err)
	}
	resumed, _, err := loadAndApply(t.Context(), fake.Writer(), path, ApplyOptions{BatchSize: 1, Limits: planmodel.PlanLimits{MaxRecordChanges: 99}})
	if err != nil || resumed.Limits.MaxRecordChanges != 2 || resumed.Work() != (planmodel.Work{RecordChanges: 2}) {
		t.Fatal("resume relaxed a saved cap", resumed, err)
	}
}
