package settings

import (
	"errors"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestResearcherPatchPreservationStaleReviewNoopAndLostResponse(t *testing.T) {
	fixture := &researcherServer{t: t, record: resource.Object{"name": "Old", "email": "retain", "future": "native metadata"}}
	server := httptest.NewServer(fixture)
	defer server.Close()
	client, writer, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "opaque"}}})
	runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
	options := ResearcherOptions{Patch: resource.Object{"name": "New"}, DryRun: true}
	preview, err := EditResearcher(t.Context(), runtime, options)
	if err != nil || fixture.writes != 0 || writetest.Document(t, preview.Value).Obj("after").Str("future") != "native metadata" {
		t.Fatal("preview changed metadata or omitted unknowns", preview, err)
	}
	plan, err := prepareResearcher(t.Context(), client, options.Patch)
	if err != nil {
		t.Fatal(err)
	}
	fixture.record["email"] = "fresh edit"
	options.DryRun, options.Expect = false, writetest.Document(t, preview.Value).Str("review_hash")
	if _, err := EditResearcher(t.Context(), runtime, options); err == nil || fixture.writes != 0 {
		t.Fatal("stale expected hash was accepted", err)
	}
	if _, err := applyReviewed(t, researcherWrite(options.Patch), writer, plan); err == nil || fixture.writes != 0 {
		t.Fatal("in-lock guard accepted changed omitted fields", err)
	}
	options.Expect = ""
	if _, err := EditResearcher(t.Context(), runtime, options); err == nil || fixture.writes != 0 {
		t.Fatal("unconfirmed edit was applied", err)
	}
	options.Expect = reviewResearcher(t, runtime, options)
	result, err := EditResearcher(t.Context(), runtime, options)
	if err != nil || !result.Outcome.Verified || fixture.record.Str("name") != "New" || fixture.record.Str("email") != "fresh edit" || fixture.record.Str("future") != "native metadata" {
		t.Fatal("metadata was not verified/preserved", result, err)
	}
	options.Expect = reviewResearcher(t, runtime, options)
	result, err = EditResearcher(t.Context(), runtime, options)
	if err != nil || result.Outcome.Outcome != "unchanged" || fixture.writes != 1 {
		t.Fatal("no-op sent a write", result, err)
	}
	options.Patch = resource.Object{"name": ""}
	options.Expect = reviewResearcher(t, runtime, options)
	fixture.reject = true
	_, err = EditResearcher(t.Context(), runtime, options)
	var failure *write.OutcomeError
	if !errors.As(err, &failure) || failure.Result.Outcome != "unchanged" || failure.Result.Verified || fixture.writes != 2 || fixture.record.Str("name") != "New" {
		t.Fatal("rejected metadata update was not reported as unchanged and unverified", err)
	}
	fixture.reject, fixture.lose = false, true
	_, err = EditResearcher(t.Context(), runtime, options)
	if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || fixture.writes != 3 || fixture.record.Str("name") != "" {
		t.Fatal("lost response was retried or omitted uncertainty", err)
	}
	assertInvalidResearcherPatches(t, runtime, options, fixture, 3)
}

func reviewResearcher(t *testing.T, runtime write.Runtime, options ResearcherOptions) string {
	t.Helper()
	options.DryRun, options.Expect = true, ""
	preview, err := EditResearcher(t.Context(), runtime, options)
	if err != nil {
		t.Fatal(err)
	}
	return writetest.Document(t, preview.Value).Str("review_hash")
}

type researcherServer struct {
	t      *testing.T
	record resource.Object
	writes int
	lose   bool
	reject bool
}

func (f *researcherServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/users/-/":
		writeSettingsText(f.t, w, `{"name":"Alice","tree":"one"}`)
	case "/api/metadata/researcher/":
		if r.Method == http.MethodPut {
			f.writes++
			if f.reject {
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
			var patch resource.Object
			body, err := io.ReadAll(r.Body)
			if err != nil {
				f.t.Error(err)
			}
			if err := jsoninput.Decode(body, &patch); err != nil {
				f.t.Error(err)
			}
			if len(patch) != 1 || patch["future"] != nil || patch["email"] != nil {
				f.t.Error("untouched fields were submitted to the closed native update schema", patch)
			}
			for key, value := range patch {
				f.record[key] = value
			}
			if f.lose {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		writeSettingsJSON(f.t, w, f.record)
	default:
		f.t.Error("unexpected researcher request", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func assertInvalidResearcherPatches(t *testing.T, runtime write.Runtime, options ResearcherOptions, fixture *researcherServer, wantWrites int) {
	t.Helper()
	for _, patch := range []resource.Object{nil, {}} {
		options.Patch = patch
		if _, err := EditResearcher(t.Context(), runtime, options); err == nil || fixture.writes != wantWrites {
			t.Fatal("invalid metadata patch accepted", patch, err)
		}
	}
}

func writeSettingsJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	body, err := resource.Encode(value)
	if err != nil {
		t.Error(err)
		return
	}
	writeSettingsText(t, w, string(body))
}

func writeSettingsText(t *testing.T, w http.ResponseWriter, text string) {
	t.Helper()
	if _, err := io.WriteString(w, text); err != nil {
		t.Error(err)
	}
}
