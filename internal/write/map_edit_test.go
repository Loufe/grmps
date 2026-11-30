package write

import (
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestMapWorkflowRejectsStaleReviewAndPreservesNativeEvidence(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "places", `{"handle":"p","gramps_id":"P1","lat":"1","long":"2","note_list":["n"],"citation_list":["c"],"future":{"exact":9007199254740993}}`)
	runtime := NewRuntime(fake.Writer(), filepath.Join(t.TempDir(), "write.lock"))
	options := MapEditOptions{Kind: resource.Places, Ref: "handle:p", Latitude: "43.65", Longitude: "-79.38", DryRun: true}
	preview, err := runtime.EditMap(t.Context(), options)
	if err != nil {
		t.Fatal(err)
	}
	changed := fake.Record(resource.Places, "p")
	changed["outside_research"] = "Retain this"
	fake.Seed(t, "places", changed)
	options.DryRun, options.Expect = false, writetest.Document(t, preview.Preview).Str("review_hash")
	if _, err := runtime.EditMap(t.Context(), options); err == nil {
		t.Fatal("stale map review was accepted")
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("stale map review sent a write", request)
		}
	}
	options.Expect = ""
	result, err := runtime.EditMap(t.Context(), options)
	stored := fake.Record(resource.Places, "p")
	if err != nil || !result.Outcome.Verified || stored.Str("lat") != options.Latitude || stored.Str("long") != options.Longitude || stored.Str("outside_research") != "Retain this" || stored.Obj("future").Str("exact") != "9007199254740993" {
		t.Fatal("map edit lost native evidence or verification", stored, result, err)
	}
	start := len(fake.Requests())
	result, err = runtime.EditMap(t.Context(), options)
	if err != nil || result.Outcome.Outcome != "unchanged" || !result.Outcome.Verified {
		t.Fatal("repeated coordinates were not a verified no-op", result, err)
	}
	for _, request := range fake.Requests()[start:] {
		if request.Method != "GET" {
			t.Fatal("unchanged coordinates sent a mutation", request)
		}
	}
}
