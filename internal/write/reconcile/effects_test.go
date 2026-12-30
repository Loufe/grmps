package reconcile

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
)

func TestLostReconcileResponseIsResolvedByReadingItsTarget(t *testing.T) {
	for _, committed := range []bool{true, false} {
		t.Run(fmt.Sprint("committed=", committed), func(t *testing.T) {
			server := grampsfake.New(t)
			before := resource.Object{"handle": "e", "gramps_id": "E1", "change": json.Number("1"), "type": "Birth", "description": "original"}
			after, _ := resource.Clone(before)
			after["description"], after["change"] = "edited description", json.Number("2")
			server.Seed(t, "events", before)
			writes := 0
			server.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if r.Method == "PUT" && r.URL.Path == "/api/events/e" {
					writes++
					if committed {
						server.Seed(t, "events", after)
					}
					w.WriteHeader(500)
					testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"lost response"}`))
					return
				}
				next(w, r)
			})
			grampsWriter := server.Writer()
			client := grampsWriter.Client()
			serverURL, tree, err := endpoint.Binding(context.Background(), client)
			if err != nil {
				t.Fatal(err)
			}
			plan := planmodel.Reconciliation{Server: serverURL, Tree: tree, Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}, Steps: []planmodel.SavedStep{{Type: resource.Events, Before: before, After: after}}}
			path := filepath.Join(t.TempDir(), "plan.json")
			if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			result, outcome, err := loadAndApply(context.Background(), grampsWriter, path, ApplyOptions{BatchSize: 1})
			if writes != 1 {
				t.Fatalf("lost response was not resolved by one read %+v %+v %v", result, outcome, err)
			}
			if committed {
				if err != nil || result.Pending != nil || result.Completed != 1 || outcome.Outcome != "updated" || result.NativeDiffComplete == nil || *result.NativeDiffComplete || result.Steps[0].Stored.Str("description") != "edited description" {
					t.Fatalf("stored write was not adopted with an incomplete diff %+v %+v %v", result, outcome, err)
				}
				return
			}
			if err == nil || result.Pending == nil || result.Completed != 0 || outcome.Outcome != "uncertain" {
				t.Fatalf("original state cleared an uncertain write %+v %+v %v", result, outcome, err)
			}
			conflicting, _ := resource.Clone(before)
			conflicting["description"] = "another edit"
			server.Seed(t, "events", conflicting)
			if _, _, err := loadAndApply(t.Context(), grampsWriter, path, ApplyOptions{BatchSize: 1}); err == nil {
				t.Fatal("conflicting resume succeeded")
			}
			onDisk, err := Load(t.Context(), path)
			if err != nil || onDisk.Pending == nil || onDisk.Pending.Target != result.Pending.Target || writes != 1 {
				t.Fatal("conflict lost pending recovery state", onDisk.Pending, err)
			}
			// The original request commits after the readback. An explicit
			// resume must adopt it without sending the update again.
			server.Seed(t, "events", after)
			resumed, _, err := loadAndApply(t.Context(), grampsWriter, path, ApplyOptions{BatchSize: 1})
			if err != nil || writes != 1 || resumed.Pending != nil || resumed.Completed != 1 {
				t.Fatalf("late commit was not recovered: %d writes, %+v, %v", writes, resumed, err)
			}
		})
	}
}

func TestPendingWriteResumesThroughItsTargetRead(t *testing.T) {
	for _, stored := range []bool{true, false} {
		t.Run(fmt.Sprint("stored=", stored), func(t *testing.T) {
			server := grampsfake.New(t)
			note := resource.Object{"handle": "n", "type": "General", "text": resource.Object{"string": "synthetic evidence"}}
			if stored {
				record, _ := resource.Clone(note)
				record["gramps_id"] = "N0001"
				server.Seed(t, "notes", record)
			}
			writes := 0
			server.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if r.Method == "POST" && r.URL.Path == "/api/notes/" {
					writes++
				}
				next(w, r)
			})
			grampsWriter := server.Writer()
			client := grampsWriter.Client()
			serverURL, tree, err := endpoint.Binding(context.Background(), client)
			if err != nil {
				t.Fatal(err)
			}
			plan := planmodel.Reconciliation{Server: serverURL, Tree: tree, Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}, Steps: []planmodel.SavedStep{{Type: resource.Notes, After: note}},
				Pending: &planmodel.PendingWrite{Target: planmodel.PendingTarget{Phase: planmodel.PendingRecords, Type: resource.Notes, Handle: "n"}, Outcome: planmodel.Outcome{Outcome: "uncertain", Affected: []planmodel.Record{{Type: "note", Handle: "n", Outcome: "uncertain"}}}}}
			path := filepath.Join(t.TempDir(), "plan.json")
			if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			result, _, err := loadAndApply(context.Background(), grampsWriter, path, ApplyOptions{BatchSize: 1})
			wantWrites := 1
			if stored {
				wantWrites = 0
			}
			if err != nil || writes != wantWrites || result.Pending != nil || result.Completed != 1 || len(server.Records(resource.Notes)) != 1 || result.NativeDiffComplete == nil || *result.NativeDiffComplete {
				t.Fatalf("pending write did not resume through its target %+v %d %v", result, writes, err)
			}
		})
	}
}

func TestPendingTargetSelectsItsPhaseStateExplicitly(t *testing.T) {
	step := resource.Object{"handle": "p1", "gramps_id": "I1"}
	family := resource.Object{"handle": "f1", "father_handle": "p1"}
	plan := planmodel.Reconciliation{Steps: []planmodel.SavedStep{{Type: resource.People, After: step}, {Type: resource.Notes, After: resource.Object{"handle": "p2"}}}, Families: []planmodel.SavedFamily{{Before: family, After: family}}}
	target := planmodel.PendingTarget{Phase: planmodel.PendingFamilies, Type: resource.Families, Handle: "f1"}
	state, err := pendingTargetState(plan, target)
	if err != nil || state.Str("handle") != "f1" {
		t.Fatal("family target did not select its planned family while records remain", state, err)
	}
	for _, stale := range []planmodel.PendingTarget{
		{Phase: planmodel.PendingRecords, Index: 1, Type: resource.People, Handle: "p2"},
		{Phase: planmodel.PendingRecords, Type: resource.Families, Handle: "p1"},
		{Phase: planmodel.PendingFamilies, Index: 0, Type: resource.Families, Handle: "f2"},
		{Phase: "merges", Type: resource.People, Handle: "p1"},
	} {
		if _, err := pendingTargetState(plan, stale); err == nil {
			t.Fatal("stale or mismatched pending target accepted", stale)
		}
	}
}

func TestUnreadFamilyWriteIsSavedAsItsPendingTarget(t *testing.T) {
	server := grampsfake.New(t)
	person := resource.Object{"handle": "p1", "gramps_id": "I1", "change": json.Number("1"), "family_list": []any{}}
	before := resource.Object{"handle": "f1", "gramps_id": "F1", "change": json.Number("1"), "father_handle": nil, "mother_handle": nil, "child_ref_list": []any{}}
	after, _ := resource.Clone(before)
	after["father_handle"] = "p1"
	server.Seed(t, "people", person)
	server.Seed(t, "families", before)
	written := false
	server.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.URL.Path == "/api/families/f1" && r.Method == http.MethodGet && written {
			w.WriteHeader(http.StatusServiceUnavailable)
			testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"read unavailable"}`))
			return
		}
		written = written || r.URL.Path == "/api/families/f1" && r.Method == http.MethodPut
		next(w, r)
	})
	grampsWriter := server.Writer()
	client := grampsWriter.Client()
	plan := planmodel.Reconciliation{Server: client.BaseURL(), Tree: "fake-tree", Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{{Type: resource.People, Record: person}, {Type: resource.Families, Record: before}},
		Families: []planmodel.SavedFamily{{Before: before, After: after, People: []planmodel.FamilyPerson{{Handle: "p1", List: "family_list", Present: true}}}}}
	path := filepath.Join(t.TempDir(), "plan.json")
	step := write.Step{Type: resource.Families, Before: before, After: after}
	result, stored, err := executeFamilyWrite(t.Context(), testWriter(t, grampsWriter), path, plan, 0, step, planFiles{})
	if !written || stored != nil || err == nil || !strings.Contains(err.Error(), "the write was stored but reading its record failed") {
		t.Fatalf("unread family write was not reported %v %v %v", written, stored, err)
	}
	want := planmodel.PendingTarget{Phase: planmodel.PendingFamilies, Type: resource.Families, Handle: "f1"}
	saved, err := Load(t.Context(), path)
	if err != nil || saved.Pending == nil || saved.Pending.Target != want || saved.Pending.Outcome.Outcome != "uncertain" || result.Pending == nil || result.Pending.Target != want {
		t.Fatalf("unread family write was not saved as its pending target %+v %+v %v", saved.Pending, result.Pending, err)
	}
	if saved.Guards[0].Record.Str("change") == "1" {
		t.Fatal("the member's native effect was not folded into its guard", saved.Guards[0])
	}
}
