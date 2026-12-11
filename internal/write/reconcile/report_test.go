package reconcile

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestReconciliationDiffDistinguishesKnownDeletionFromNotStartedUpdate(t *testing.T) {
	person := resource.Object{"handle": "p", "gramps_id": "I1", "future": "keep"}
	before := planmodel.Reconciliation{Steps: []planmodel.SavedStep{{Type: resource.People, Before: person, After: person}}}
	if diff := reconciliationDiffs(before, before); len(diff) != 0 {
		t.Fatal("pending update reported deleted", diff)
	}
	after := before
	after.NativeEffects = []planmodel.RecordEffect{{Type: resource.People, Handle: "p", Before: person, After: nil}}
	diff := reconciliationDiffs(before, after)
	if len(diff) != 1 || diff[0].Action != "deleted" {
		t.Fatal("known native deletion omitted", diff)
	}
}

func TestReconciliationDiffUsesFirstPriorEffectForEachRecord(t *testing.T) {
	person := resource.Object{"handle": "shared", "gramps_id": "I1", "gender": 1}
	sourceBefore := resource.Object{"handle": "shared", "gramps_id": "S1", "title": "Original"}
	sourceAfter := resource.Object{"handle": "shared", "gramps_id": "S1", "title": "Updated"}
	note := resource.Object{"handle": "unchanged", "gramps_id": "N1"}
	before := planmodel.Reconciliation{NativeEffects: []planmodel.RecordEffect{
		{Type: resource.Sources, Handle: "shared", After: sourceBefore},
		{Type: resource.People, Handle: "shared", Before: person},
		{Type: resource.People, Handle: "shared", After: person},
	}}
	after := planmodel.Reconciliation{NativeEffects: []planmodel.RecordEffect{
		{Type: resource.People, Handle: "shared", Before: person, After: person, Unknown: true},
		{Type: resource.Sources, Handle: "shared", Before: sourceAfter, After: sourceAfter},
		{Type: resource.Notes, Handle: "unchanged", Before: note, After: note},
	}}
	want := []planmodel.RecordDiff{
		write.Diff(resource.People, nil, person),
		write.Diff(resource.Sources, sourceBefore, sourceAfter),
	}
	want[0].Uncertain = true
	if got := reconciliationDiffs(before, after); !reflect.DeepEqual(got, want) {
		t.Fatalf("reconciliationDiffs = %+v, want %+v", got, want)
	}
}

func TestReconciliationStatusReportsPendingNativeVerificationOffline(t *testing.T) {
	pending := planmodel.Outcome{Outcome: "uncertain", Affected: []planmodel.Record{{Type: "person", Handle: "p", Outcome: "uncertain"}}, Recovery: []string{"Inspect native transaction history"}}
	target := planmodel.PendingTarget{Phase: planmodel.PendingRecords, Type: resource.People, Handle: "p"}
	plan := planmodel.Reconciliation{Steps: []planmodel.SavedStep{{Type: resource.People, After: resource.Object{"handle": "p"}}}, Pending: &planmodel.PendingWrite{Target: target, Outcome: pending}, Guards: []resource.RecordSnapshot{{Type: resource.People, Record: resource.Object{"handle": "p", "future": "private snapshot"}}}}
	status := Status(plan)
	if status.Complete || status.NextPhase != PhaseRecoveryRequired || !reflect.DeepEqual(*status.PendingNative, pending) || *status.PendingTarget != target {
		t.Fatal("offline status hid saved uncertain effects", status)
	}
	encoded, err := resource.Encode(status)
	if err != nil || strings.Contains(string(encoded), "private snapshot") {
		t.Fatalf("offline status exposed raw snapshots: %s %v", encoded, err)
	}
}

func TestReconciliationFailureDetailsRetainsProgressAndNestedEffects(t *testing.T) {
	source := resource.Object{"handle": "s1", "gramps_id": "S1", "title": "Register"}
	before := planmodel.Reconciliation{Steps: []planmodel.SavedStep{{Type: resource.Sources, After: source}}}
	plan := planmodel.Reconciliation{Completed: 1, Steps: []planmodel.SavedStep{{Type: resource.Sources, After: source, Stored: source}}}
	personBefore := resource.Object{"handle": "p1", "gramps_id": "I1", "birth_ref_index": 0}
	personAfter := resource.Object{"handle": "p1", "gramps_id": "I1", "birth_ref_index": -1}
	nativeDiff := write.Diff(resource.People, personBefore, personAfter)
	nativeDiff.Uncertain = true
	for _, nested := range []bool{false, true} {
		t.Run(fmt.Sprintf("native_failure_%t", nested), func(t *testing.T) {
			outcome := planmodel.Outcome{Outcome: "partial", Verified: false}
			err := errors.New("progress save failed")
			if nested {
				incomplete := false
				err = errors.Join(&write.OutcomeError{Result: planmodel.Outcome{DiffComplete: &incomplete}, Diff: []planmodel.RecordDiff{nativeDiff}, Details: resource.Object{"receipt": "native-receipt.json"}, Err: errors.New("readback failed")}, err)
			}
			failure := reconciliationFailure(before, plan, "plan.json", false, outcome, err)
			value, typed := failure.Details.(ApplyFailure)
			diffs := failure.Diff
			want := 1
			if nested {
				want++
			}
			if !typed || value.Completed != 1 || value.Plan != "plan.json" || len(diffs) != want || diffs[0].Type != "source" || diffs[0].Action != "created" || *failure.Result.DiffComplete != !nested {
				t.Fatal("failure lost the completed prefix or misreported completeness", value)
			}
			if nested && (!diffs[1].Uncertain || value.Failure.(resource.Object).Str("receipt") != "native-receipt.json") {
				t.Fatal("failure lost uncheckpointed native evidence", value)
			}
		})
	}
}
