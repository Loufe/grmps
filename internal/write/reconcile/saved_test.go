package reconcile

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestLoadReconciliationRejectsAmbiguousUploadRecovery(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*planmodel.Reconciliation)
	}{
		{"duplicate pending upload", func(p *planmodel.Reconciliation) { p.Uploads = append(p.Uploads, p.Uploads[0]) }},
		{"duplicate bound handle", func(p *planmodel.Reconciliation) {
			u := p.Uploads[0]
			u.Placeholder, u.Sent, u.Handle = "second", true, "returned"
			p.Uploads[0].Sent, p.Uploads[0].Handle = true, "returned"
			p.Uploads = append(p.Uploads, u)
		}},
		{"invalid digest", func(p *planmodel.Reconciliation) { p.Uploads[0].SHA256 = strings.Repeat("g", 64) }},
		{"relative original path", func(p *planmodel.Reconciliation) { p.Uploads[0].File = "scan.jpg" }},
		{"handle without sent intent", func(p *planmodel.Reconciliation) { p.Uploads[0].Handle = "returned" }},
		{"verification without handle", func(p *planmodel.Reconciliation) { p.Uploads[0].Sent, p.Uploads[0].Verified = true, true }},
		{"original for another handle", func(p *planmodel.Reconciliation) {
			p.Uploads[0].Sent, p.Uploads[0].Handle = true, "returned"
			p.Uploads[0].Original = resource.Object{"handle": "another"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "plan.json")
			plan := planmodel.Reconciliation{
				Server: "http://localhost/api/", Tree: "test",
				Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{},
				Uploads: []planmodel.SavedUpload{{Placeholder: "pending", File: filepath.Join(t.TempDir(), "scan.jpg"), SHA256: strings.Repeat("0", 64), Bytes: 12, MIME: "image/jpeg"}},
			}
			if err := saveReconciliationPlan(t.Context(), file, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(t.Context(), file); err != nil {
				t.Fatal("valid pending upload rejected", err)
			}
			tc.change(&plan)
			if err := saveReconciliationPlan(t.Context(), file, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(t.Context(), file); err == nil {
				t.Fatal("invalid recovery state accepted")
			}
		})
	}
}

func TestLoadReconciliationRejectsMalformedNativeEffectMetadata(t *testing.T) {
	for _, tc := range []struct {
		effect   planmodel.RecordEffect
		from, to string
	}{
		{effect: planmodel.RecordEffect{Type: resource.People, Handle: "p"}, from: `"type":"people"`, to: `"type":"unknown"`},
		{effect: planmodel.RecordEffect{Type: resource.People, Handle: "../p"}},
		{effect: planmodel.RecordEffect{Type: resource.People, Handle: "p", Before: resource.Object{"handle": "another"}}},
		{effect: planmodel.RecordEffect{Type: resource.People, Handle: "p", After: resource.Object{"handle": "other"}}},
	} {
		plan := planmodel.Reconciliation{Server: "http://example.invalid/api/", Tree: "tree", Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}, NativeEffects: []planmodel.RecordEffect{tc.effect}}
		path := filepath.Join(t.TempDir(), "plan.json")
		if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
			t.Fatal(err)
		}
		replaceSavedText(t, path, tc.from, tc.to)
		if _, err := Load(t.Context(), path); err == nil {
			t.Fatalf("malformed effects accepted %+v %s", tc.effect, tc.to)
		}
	}
}

// replaceSavedText edits a saved plan's bytes to hold a value its typed model
// cannot express; an empty from leaves the file unchanged.
func replaceSavedText(t *testing.T, path, from, to string) {
	t.Helper()
	if from == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(from)) {
		t.Fatalf("saved plan has no %s: %s", from, data)
	}
	if err := os.WriteFile(path, bytes.Replace(data, []byte(from), []byte(to), 1), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadReconciliationRequiresCanonicalTypeNames(t *testing.T) {
	for _, tc := range []struct {
		name     string
		change   func(*planmodel.Reconciliation)
		from, to string
	}{
		{name: "singular step type", from: `"type":"notes"`, to: `"type":"note"`},
		{name: "plural result type", change: func(p *planmodel.Reconciliation) {
			p.Results["note"] = planmodel.ResultReference{Type: "notes", Handle: "n1"}
		}},
		{name: "singular guard type", from: `"type":"people"`, to: `"type":"person"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "plan.json")
			plan := planmodel.Reconciliation{
				Server: "http://localhost/api/", Tree: "test",
				Steps:   []planmodel.SavedStep{{Type: resource.Notes, After: resource.Object{"handle": "n1"}}},
				Results: map[string]planmodel.ResultReference{"note": {Type: "note", Handle: "n1"}},
				Guards:  []resource.RecordSnapshot{{Type: resource.People, Record: resource.Object{"handle": "p1"}}},
			}
			if err := saveReconciliationPlan(t.Context(), file, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(t.Context(), file); err != nil {
				t.Fatal("canonical plan rejected", err)
			}
			if tc.change != nil {
				tc.change(&plan)
			}
			if err := saveReconciliationPlan(t.Context(), file, plan, planFiles{}); err != nil {
				t.Fatal(err)
			}
			replaceSavedText(t, file, tc.from, tc.to)
			if _, err := Load(t.Context(), file); err == nil {
				t.Fatal("type alias accepted in a saved plan")
			}
		})
	}
}

func TestCheckpointsReuseTheEncodedPlanBody(t *testing.T) {
	file := filepath.Join(t.TempDir(), "plan.json")
	plan := planmodel.Reconciliation{
		Server: "http://localhost/api/", Tree: "test",
		Steps:   []planmodel.SavedStep{{Type: resource.Notes, After: resource.Object{"handle": "n1"}}},
		Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{},
	}
	files := planFiles{body: &encodedBody{}}
	body, err := files.encodeBody(plan)
	if err != nil {
		t.Fatal(err)
	}
	plan.Steps[0].Stored, plan.Completed = resource.Object{"handle": "n1", "gramps_id": "N1"}, 1
	if again, err := files.encodeBody(plan); err != nil || &again[0] != &body[0] {
		t.Fatal("progress change re-encoded the immutable body", err)
	}
	if err := saveReconciliationPlan(t.Context(), file, plan, files); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(t.Context(), file)
	if err != nil || loaded.Completed != 1 || loaded.Steps[0].Stored.Str("gramps_id") != "N1" || loaded.Server != plan.Server {
		t.Fatal("checkpoint lost progress or body", loaded, err)
	}
	plan.Tree = "other"
	if changed, err := files.encodeBody(plan); err != nil || bytes.Equal(changed, body) {
		t.Fatal("a different binding reused the cached body", err)
	}
}

// A failed progress save after a stored write keeps the previous plan; resume
// rereads the planned record and adopts it without writing it again.
func TestFailedProgressSaveResumesWithoutRewriting(t *testing.T) {
	fake := grampsfake.New(t)
	plan, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{{Type: "note", Input: resource.Object{"type": "General", "text": resource.Object{"string": "source evidence"}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	mutations := func() int {
		count := 0
		for _, request := range fake.Requests() {
			if request.Method != http.MethodGet {
				count++
			}
		}
		return count
	}
	saveErr := errors.New("disk full")
	files := planFiles{save: func(path string, data []byte) error {
		if mutations() > 0 {
			return saveErr
		}
		return atomicfile.Replace(path, atomicfile.Bytes(data))
	}}
	if _, _, err := loadAndApply(t.Context(), fake.Writer(), path, ApplyOptions{BatchSize: 1, files: files}); !errors.Is(err, saveErr) {
		t.Fatal("failed progress save not reported", err)
	}
	if saved, err := Load(t.Context(), path); err != nil || saved.Completed != 0 {
		t.Fatal("failed save changed the saved plan", saved.Completed, err)
	}
	writes := mutations()
	result, _, err := loadAndApply(t.Context(), fake.Writer(), path, ApplyOptions{BatchSize: 1})
	if err != nil || result.Completed != 1 || mutations() != writes || len(fake.Records(resource.Notes)) != 1 {
		t.Fatal("resume rewrote the stored record", result.Completed, mutations(), writes, err)
	}
}

// Stored records grow progress, so a checkpoint can outgrow the size Load
// reads; it is refused and the last readable checkpoint stays published.
func TestCheckpointPastTheLoadLimitKeepsTheLastReadablePlan(t *testing.T) {
	fake := grampsfake.New(t)
	plan, err := Prepare(t.Context(), fake.Client(), []planmodel.Operation{{Type: "note", Input: resource.Object{"type": "General", "text": resource.Object{"string": "source evidence"}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	initial, err := encodeReconciliationPlan(plan, planFiles{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := encodeReconciliationPlan(plan, planFiles{limit: len(initial) - 1}); !errors.Is(err, fileinput.ErrTooLarge) {
		t.Fatal("oversized new plan accepted", err)
	}
	if err := Create(path, plan); err != nil {
		t.Fatal(err)
	}
	_, _, err = loadAndApply(t.Context(), fake.Writer(), path, ApplyOptions{BatchSize: 1, files: planFiles{limit: len(initial)}})
	if !errors.Is(err, fileinput.ErrTooLarge) || !strings.Contains(err.Error(), "last readable checkpoint") || len(fake.Records(resource.Notes)) != 1 {
		t.Fatal("oversized checkpoint not refused after the write", err)
	}
	if saved, err := os.ReadFile(path); err != nil || !bytes.Equal(saved, initial) {
		t.Fatal("refused checkpoint replaced the readable plan", err)
	}
}

func TestCheckpointAliasKeepsOneAuthoritativePlan(t *testing.T) {
	directory := t.TempDir()
	canonical := filepath.Join(directory, "canonical.json")
	alias := filepath.Join(directory, "alias.json")
	plan := planmodel.Reconciliation{Server: "http://localhost/api/", Tree: "test", Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}}
	if err := saveReconciliationPlan(t.Context(), canonical, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canonical, alias); err != nil {
		t.Skip("symlink unavailable", err)
	}
	plan.Tree = "updated"
	if err := saveReconciliationPlan(t.Context(), alias, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(alias)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("checkpoint replaced the alias with a divergent plan", err)
	}
	loaded, err := Load(t.Context(), canonical)
	if err != nil || loaded.Tree != "updated" {
		t.Fatal("canonical checkpoint not updated", loaded, err)
	}
}

// A saved plan's baseline checksum is the json.Marshal digest importplan
// writes; validation must keep reading those exact bytes.
func TestSavedBaselineChecksumUsesTheBundleHash(t *testing.T) {
	baseline := collection.Bundle{Version: 4, Origin: collection.Origin{Format: "gedcom", Path: "<tree&a>.ged", SHA256: "abc", Bytes: 3}, Complete: true}
	data, err := json.Marshal(&baseline)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if hash, err := importplan.BundleHash(baseline); err != nil || hash != digest || hash != "eba2d4310ff00e9f2df867dc235eebe4c0071f0fb70cc8370a0cf6522f62f2ea" {
		t.Fatalf("baseline checksum changed: %s %v", hash, err)
	}
	provenance := &planmodel.ImportProvenance{Format: "gedcom", SHA256: "abc", Baseline: &baseline, BaselineSHA256: digest}
	if err := validateSavedProvenance(planmodel.Reconciliation{Provenance: provenance}); err != nil {
		t.Fatal(err)
	}
	provenance.BaselineSHA256 = strings.Repeat("0", 64)
	if err := validateSavedProvenance(planmodel.Reconciliation{Provenance: provenance}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal(err)
	}
}
