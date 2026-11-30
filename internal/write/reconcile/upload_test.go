package reconcile

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
)

func TestUploadFailureRetainsInvocationOutcome(t *testing.T) {
	checkpointErr := errors.New("checkpoint save failed")
	for _, test := range []struct {
		name           string
		failure        string
		failCheckpoint bool
		wantHandle     bool
		wantOutcome    planmodel.Status
	}{
		{name: "digest verification", failure: "digest", wantHandle: true, wantOutcome: "uncertain"},
		{name: "record readback", failure: "readback", wantHandle: true, wantOutcome: "uncertain"},
		{name: "lost response", failure: "response", wantOutcome: "uncertain"},
		{name: "lost response and checkpoint", failure: "response", failCheckpoint: true, wantOutcome: "uncertain"},
		{name: "successful upload and failed checkpoint", failure: "checkpoint", failCheckpoint: true, wantHandle: true, wantOutcome: "uncertain"},
		{name: "cancellation", failure: "cancel", wantOutcome: "uncertain"},
		{name: "rejection", failure: "reject", wantOutcome: "unchanged"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := grampsfake.New(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			committed := overrideUploadFailure(fake, test.failure, cancel)
			grampsWriter := fake.Writer()
			client := grampsWriter.Client()
			file := writetest.OriginalFile(t, "synthetic original")
			original, err := resource.InspectMedia(t.Context(), file, nil)
			if err != nil {
				t.Fatal(err)
			}
			plan := planmodel.Reconciliation{Server: client.BaseURL(), Tree: "fake-tree", Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}, Uploads: []planmodel.SavedUpload{{Placeholder: "pending-media", File: file, Bytes: original.Bytes, SHA256: original.SHA256, MIME: original.MIME}}}
			path := filepath.Join(t.TempDir(), "plan.json")
			if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			files := planFiles{save: func(path string, data []byte) error {
				if test.failCheckpoint && committed.Load() {
					return checkpointErr
				}
				return atomicfile.Replace(path, atomicfile.Bytes(data))
			}}
			result, outcome, err := loadAndApply(ctx, grampsWriter, path, ApplyOptions{BatchSize: 1, files: files})
			if err == nil || outcome.Outcome != test.wantOutcome || outcome.Verified {
				t.Fatalf("outcome=%+v error=%v", outcome, err)
			}
			if test.failure == "reject" {
				if len(fake.Records(resource.Media)) != 0 || len(outcome.Affected) != 0 || result.Uploads[0].Sent {
					t.Fatal("rejected upload counted as a write", outcome)
				}
				return
			}
			var failure *write.OutcomeError
			if len(fake.Records(resource.Media)) != 1 || len(outcome.Affected) != 1 {
				t.Fatal("committed upload or original outcome lost", outcome, err)
			}
			if test.failure != "digest" && test.failure != "readback" && test.failure != "checkpoint" && (!errors.As(err, &failure) || failure.Result.Outcome != "uncertain") {
				t.Fatal("original upload outcome lost", err)
			}
			record := outcome.Affected[0]
			if record.Type != "media" || record.Outcome != "uncertain" || record.Verified || (record.Handle != "") != test.wantHandle || record.Handle != result.Uploads[0].Handle {
				t.Fatal("upload identity lost", record, result.Uploads[0])
			}
			if test.failCheckpoint && !errors.Is(err, checkpointErr) {
				t.Fatal("checkpoint failure lost", err)
			}
			if test.failure == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("cancellation lost", err)
			}
		})
	}
}

func TestUploadResultsOnlyIncludesThisInvocation(t *testing.T) {
	prior := []planmodel.SavedUpload{{Placeholder: "earlier", Sent: true, Handle: "m"}}
	if outcome := uploadResults(prior, prior); outcome.Outcome != "unchanged" || len(outcome.Affected) != 0 {
		t.Fatal("previous upload counted again", outcome)
	}
	verified := append([]planmodel.SavedUpload(nil), prior...)
	verified[0].Verified = true
	verified[0].Original = resource.Object{"handle": "m", "gramps_id": "O1"}
	if outcome := uploadResults(prior, verified); outcome.Outcome != "created" || !outcome.Verified || len(outcome.Affected) != 1 || outcome.Affected[0].GrampsID != "O1" {
		t.Fatal("completed recovery lost", outcome)
	}
}

func TestFailedUploadIntentIsNotReportedAsDispatched(t *testing.T) {
	fake := grampsfake.New(t)
	file := writetest.OriginalFile(t, "synthetic original")
	original, err := resource.InspectMedia(t.Context(), file, nil)
	if err != nil {
		t.Fatal(err)
	}
	upload := planmodel.SavedUpload{Placeholder: "pending-media", File: file, Bytes: original.Bytes, SHA256: original.SHA256, MIME: original.MIME}
	plan := planmodel.Reconciliation{Uploads: []planmodel.SavedUpload{upload}}
	saveErr := errors.New("intent save failed")
	files := planFiles{save: func(string, []byte) error { return saveErr }}
	result, err := applyUploads(t.Context(), testWriter(t, fake.Writer()), filepath.Join(t.TempDir(), "plan.json"), plan, files)
	outcome := uploadResults([]planmodel.SavedUpload{upload}, result.Uploads)
	if !errors.Is(err, saveErr) || result.Uploads[0].Sent || outcome.Outcome != "unchanged" || len(outcome.Affected) != 0 || len(fake.Records(resource.Media)) != 0 {
		t.Fatal("failed intent reported an upload", outcome, err)
	}
}

func TestRecoverMediaRejectsHandleBoundToAnotherUpload(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "media", `{"handle":"m","gramps_id":"O1","mime":"text/plain"}`)
	path := filepath.Join(t.TempDir(), "plan.json")
	pending := planmodel.SavedUpload{Placeholder: "first", File: filepath.Join(t.TempDir(), "missing.txt"), SHA256: strings.Repeat("0", 64), Bytes: 10, MIME: "text/plain", Sent: true}
	bound := pending
	bound.Placeholder, bound.Handle, bound.Original = "second", "m", resource.Object{"handle": "m"}
	plan := planmodel.Reconciliation{Server: fake.Client().BaseURL(), Tree: "fake-tree", Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}, Uploads: []planmodel.SavedUpload{pending, bound}}
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	runtime := write.NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	plans := lockedPlans(fake, runtime.LockPath)
	if _, err := RecoverMedia(t.Context(), runtime, path, "first", "handle:m"); err == nil || !strings.Contains(err.Error(), "already bound") {
		t.Fatal("duplicate recovery handle accepted", err)
	}
	if len(*plans) == 0 || slices.ContainsFunc(*plans, func(plan string) bool { return plan != path }) {
		t.Fatal("recovery did not hold the write lock for its plan", *plans)
	}
	saved, err := Load(t.Context(), path)
	if err != nil || saved.Uploads[0].Handle != "" {
		t.Fatal("failed recovery changed plan", saved, err)
	}
	for _, request := range fake.Requests() {
		if strings.HasSuffix(request.Path, "/file") || request.Method != "GET" {
			t.Fatal("duplicate identity reached file or write workflow", request)
		}
	}
}

func overrideUploadFailure(fake *grampsfake.Server, failure string, cancel context.CancelFunc) *atomic.Bool {
	committed := &atomic.Bool{}
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/media/" {
			if failure == "reject" {
				http.Error(w, "upload rejected", http.StatusForbidden)
				return
			}
			if failure == "response" || failure == "cancel" {
				next(httptest.NewRecorder(), r)
				committed.Store(true)
				if failure == "cancel" {
					cancel()
					<-r.Context().Done()
					return
				}
				http.Error(w, "lost upload response", http.StatusInternalServerError)
				return
			}
			committed.Store(true)
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/media/") && (failure == "readback") != strings.HasSuffix(r.URL.Path, "/file") && (failure == "readback" || failure == "digest") {
			http.Error(w, "verification unavailable", http.StatusForbidden)
			return
		}
		next(w, r)
	})
	return committed
}

// bindUpload binds only a record's own media_list. This fails when a schema
// upgrade holds a media reference anywhere else.
func TestPinnedSchemaHoldsMediaReferencesOnlyInRecordMediaLists(t *testing.T) {
	found := 0
	var find func(node *schema.Node, path string, visiting map[*schema.Node]bool)
	find = func(node *schema.Node, path string, visiting map[*schema.Node]bool) {
		s, err := schema.Resolve(node)
		if err != nil {
			t.Fatal(err)
		}
		if s.ReadOnly || visiting[s] {
			return
		}
		visiting[s] = true
		defer delete(visiting, s)
		if s.Name == "MediaReference" {
			found++
			if path != ".media_list[]" {
				t.Errorf("media reference at %s", path)
			}
		}
		for name, property := range s.Properties {
			find(property, path+"."+name, visiting)
		}
		if s.Items != nil {
			find(s.Items, path+"[]", visiting)
		}
	}
	for _, kind := range resource.Types {
		root, err := schema.Record(kind.Kind())
		if err != nil {
			t.Fatal(err)
		}
		find(root, "", map[*schema.Node]bool{})
	}
	if found != 6 {
		t.Fatalf("found %d record media lists, want 6", found)
	}
}

func TestUploadBindingPreservesMetadataAcrossCombinedSteps(t *testing.T) {
	literal := map[string]any{"handle": "first", "media_list": []any{map[string]any{"ref": "second"}}}
	expectedLiteral, err := resource.Clone(literal)
	if err != nil {
		t.Fatal(err)
	}
	owner := resource.Object{"handle": "owner", "media_list": []any{map[string]any{"ref": "existing"}}, "future": literal, "extended": literal}
	expectedOwner, err := resource.Clone(owner)
	if err != nil {
		t.Fatal(err)
	}
	after, err := resource.Clone(owner)
	if err != nil {
		t.Fatal(err)
	}
	crop := []any{1, 2, 90, 95}
	after["media_list"] = append(after["media_list"].([]any), map[string]any{"ref": "first", "rect": crop, "future": literal}, map[string]any{"ref": "second", "private": true})
	plan := planmodel.Reconciliation{
		Steps: []planmodel.SavedStep{
			{Type: resource.Media, After: resource.Object{"handle": "first", "desc": "First original", "future": literal}},
			{Type: resource.Media, After: resource.Object{"handle": "second", "desc": "Second original"}},
			{Type: resource.People, Before: owner, After: after},
		},
		Uploads: []planmodel.SavedUpload{
			{Placeholder: "first", Handle: "uploaded-first", Original: resource.Object{"handle": "uploaded-first", "gramps_id": "O1"}},
			{Placeholder: "second", Handle: "uploaded-second", Original: resource.Object{"handle": "uploaded-second", "gramps_id": "O2"}},
		},
		Results: map[string]planmodel.ResultReference{"first": {Type: "media", Handle: "first"}, "second": {Type: "media", Handle: "second"}},
	}
	for i, upload := range plan.Uploads {
		if err := bindUpload(&plan, i); err != nil {
			t.Fatal(err)
		}
		step := plan.Steps[i]
		if step.After.Str("handle") != upload.Handle || !reflect.DeepEqual(step.Before, upload.Original) || plan.Results[upload.Placeholder].Handle != upload.Handle {
			t.Fatal("media identity binding lost", step, plan.Results)
		}
	}
	refs := resource.List(plan.Steps[2].After["media_list"])
	if len(refs) != 3 || refs[0].Str("ref") != "existing" || refs[1].Str("ref") != "uploaded-first" || refs[2].Str("ref") != "uploaded-second" || !reflect.DeepEqual(refs[1]["rect"], crop) || refs[2]["private"] != true {
		t.Fatal("combined attachments lost metadata or identity", refs)
	}
	for _, value := range []any{plan.Steps[0].After["future"], plan.Steps[2].After["future"], plan.Steps[2].After["extended"], refs[1]["future"]} {
		if !reflect.DeepEqual(value, map[string]any(expectedLiteral)) {
			t.Fatal("literal metadata was rebound", value)
		}
	}
	if !reflect.DeepEqual(owner, expectedOwner) || plan.Steps[0].After.Str("desc") != "First original" || plan.Steps[1].After.Str("desc") != "Second original" {
		t.Fatal("binding changed snapshots or media metadata", plan.Steps)
	}
}
