package reconcile

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func testBundleHash(t *testing.T, b collection.Bundle) string {
	t.Helper()
	hash, err := importplan.BundleHash(b)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func preparationFiles(t *testing.T, fake *grampsfake.Server, b collection.Bundle, matches []importplan.Match, previous *importplan.PreviousImport) (string, string) {
	t.Helper()
	server, tree, err := endpoint.Binding(t.Context(), fake.Client())
	if err != nil {
		t.Fatal(err)
	}
	mapping := importplan.Mapping{Version: 5, Server: server, Tree: tree, SourceSHA256: b.Origin.SHA256, BundleSHA256: testBundleHash(t, b), Records: matches}
	mapping.Previous = previous
	root := t.TempDir()
	for name, value := range map[string]any{"bundle.json": b, "mapping.json": mapping} {
		data, err := resource.Encode(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "bundle.json"), filepath.Join(root, "mapping.json")
}

// prepareCollection loads a collection and its mapping as import prepare does.
func prepareCollection(t *testing.T, client *gramps.Client, path, mapping string, o CollectionPrepareOptions) (PreparedCollection, error) {
	t.Helper()
	input, err := importplan.LoadCollectionPreparation(t.Context(), path, mapping)
	if err != nil {
		t.Fatal(err)
	}
	return PrepareLoadedCollection(t.Context(), client, input, o)
}

func simplePreparationBundle() collection.Bundle {
	return collection.Bundle{Version: collection.BundleVersion, Origin: collection.Origin{Format: "test", SHA256: strings.Repeat("a", 64)}, Complete: true, Selected: []string{"person:1"}, Selection: collection.Selection{People: []string{"person:1"}, MaxPeople: 100}, Records: []collection.Record{{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}}, {Ref: "name:1", Kind: "name", Name: &collection.Name{Given: "Alice", Surname: "Example"}}}, Links: []collection.Link{{From: "person:1", To: "name:1", Kind: "name"}}}
}

func TestImportDryRunValidatesReconciliationFamilies(t *testing.T) {
	fake := grampsfake.New(t)
	b := simplePreparationBundle()
	b.Records = append(b.Records, collection.Record{Ref: "family:1", Kind: "family"})
	b.Links = append(b.Links, collection.Link{From: "family:1", To: "person:1", Kind: "father"}, collection.Link{From: "family:1", To: "person:1", Kind: "mother"})
	branch, mapping := preparationFiles(t, fake, b, []importplan.Match{{Source: "person:1", Kind: "person", Action: "create"}, {Source: "family:1", Kind: "family", Action: "create"}}, nil)
	for _, dryRun := range []bool{true, false} {
		prepared, err := prepareCollection(t, fake.Client(), branch, mapping, CollectionPrepareOptions{DryRun: dryRun})
		if err == nil || !strings.Contains(err.Error(), "both parent positions") {
			t.Fatal("invalid family passed preparation", dryRun, err)
		}
		if prepared.Report.Ready || !strings.Contains(fmt.Sprint(prepared.Report.Issues), "reconciliation_failed") {
			t.Fatal("planner failure missing from structured preview", prepared.Report)
		}
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("family validation wrote Gramps records", request)
		}
	}
	files, err := os.ReadDir(filepath.Dir(branch))
	if err != nil || len(files) != 2 {
		t.Fatal("preparation published a file", files, err)
	}
}

func TestCollectionPreparationBuildsProvenanceWithoutPublishing(t *testing.T) {
	fake := grampsfake.New(t)
	b := simplePreparationBundle()
	branch, mapping := preparationFiles(t, fake, b, []importplan.Match{{Source: "person:1", Kind: "person", Action: "create"}}, nil)
	original, _ := os.ReadFile(branch)
	for _, dryRun := range []bool{true, false} {
		prepared, err := prepareCollection(t, fake.Client(), branch, mapping, CollectionPrepareOptions{DryRun: dryRun})
		if err != nil || !prepared.Report.Ready || len(prepared.Plan.Steps) != 1 {
			t.Fatal("preparation failed", prepared, err)
		}
		if dryRun {
			if prepared.Plan.Provenance != nil || prepared.Report.Reconciliation == nil || prepared.Preview != nil {
				t.Fatal("dry run lost reconciliation report", prepared)
			}
		} else if prepared.Plan.Provenance == nil || prepared.Plan.Provenance.SHA256 != b.Origin.SHA256 || prepared.Plan.Provenance.Baseline == nil || len(prepared.Plan.Provenance.Mappings) != 1 || prepared.Preview == nil || prepared.Preview.Provenance.BaselineSHA256 == "" {
			t.Fatal("prepared plan lost provenance", prepared)
		}
	}
	after, _ := os.ReadFile(branch)
	files, err := os.ReadDir(filepath.Dir(branch))
	if err != nil || len(files) != 2 || !bytes.Equal(original, after) {
		t.Fatal("preparation changed local inputs or published a plan", files, err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("preparation wrote Gramps records", request)
		}
	}
}

func TestCollectionPreparationSharesOneComparisonAcrossCorrectionsAndGuards(t *testing.T) {
	for _, mode := range []string{"unchanged", "intervening edit", "failed comparison", "failed correction check"} {
		t.Run(mode, func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "people", `{"handle":"p","primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example","primary":true}]},"event_ref_list":[{"ref":"e","role":"Primary"}],"birth_ref_index":0,"death_ref_index":-1}`)
			fake.SeedJSON(t, "events", `{"handle":"e","type":"Birth","description":"Recorded birth","private":false}`)
			fake.SeedJSON(t, "sources", `{"handle":"historical","title":"Previous source"}`)
			b := simplePreparationBundle()
			b.Records = append(b.Records, collection.Record{Ref: "event:1", Kind: "event", Label: "Birth", Event: &collection.Event{}})
			old := b
			old.Records = append(append([]collection.Record{}, b.Records...), collection.Record{Ref: "source:old", Kind: "source", Label: "Previous source"})
			old.Links = append(append([]collection.Link{}, b.Links...), collection.Link{From: "person:1", To: "event:1", Kind: "event"})
			previous := &importplan.PreviousImport{Bundle: old, BundleSHA256: testBundleHash(t, old), Targets: []importplan.PreviousTarget{
				{Source: "person:1", Kind: "person", Handle: "p", Snapshot: fake.Record(resource.People, "p")},
				{Source: "event:1", Kind: "event", Handle: "e", Snapshot: fake.Record(resource.Events, "e")},
				{Source: "source:old", Kind: "source", Handle: "historical", Snapshot: fake.Record(resource.Sources, "historical")},
			}}
			matches := []importplan.Match{{Source: "person:1", Kind: "person", Action: "existing", Ref: "p"}, {Source: "event:1", Kind: "event", Action: "existing", Ref: "e"}}
			var historicalReads atomic.Int32
			var preparing atomic.Bool
			overridePreparationReads(t, fake, mode, &historicalReads, &preparing)
			branch, mapping := preparationFiles(t, fake, b, matches, previous)
			comparison, err := importplan.CompareImports(t.Context(), fake.Client(), b, *previous, matches)
			if err != nil || len(comparison.LinkCorrections) != 1 || comparison.LinkCorrections[0].Blocked != "" {
				t.Fatal("invalid correction fixture", comparison, err)
			}
			historicalReads.Store(0)
			preparing.Store(true)
			prepared, err := prepareCollection(t, fake.Client(), branch, mapping, CollectionPrepareOptions{DryRun: true, Convert: importplan.PrepareOptions{AcceptChanges: comparison.RequiredReviews(), CorrectLinks: []string{comparison.LinkCorrections[0].Key}}})
			// Comparison, fresh guard binding, then the correction's final reconciliation check.
			wantReads := int32(3)
			if mode == "intervening edit" {
				wantReads = 2
			}
			if mode == "failed comparison" {
				wantReads = 1
			}
			if historicalReads.Load() != wantReads {
				t.Fatal("preparation repeated comparison or omitted fresh guard check", historicalReads.Load(), err)
			}
			switch mode {
			case "failed comparison":
				if err == nil || prepared.Report.Ready || prepared.Report.Comparison != nil {
					t.Fatal("failed comparison was retried or reported ready", prepared.Report, err)
				}
			case "failed correction check":
				if err == nil || !strings.Contains(err.Error(), "validate reviewed link corrections") || prepared.Report.Ready || prepared.Report.CorrectionEffects != nil || prepared.Report.Work != nil || prepared.Plan.Provenance != nil {
					t.Fatal("failed final correction check continued to limits/provenance or lost diagnostics", prepared, err)
				}
			case "intervening edit":
				if err == nil || prepared.Report.Ready || !strings.Contains(err.Error(), "changed during preparation") {
					t.Fatal("comparison snapshot was replaced or stale guard accepted", prepared.Report, err)
				}
			default:
				if err != nil || !prepared.Report.Ready || len(prepared.Report.CorrectionEffects) != 1 {
					t.Fatal("reviewed correction failed", prepared.Report, err)
				}
				step := prepared.Plan.Steps[0]
				if step.After.Str("birth_ref_index") != "-1" || len(resource.List(step.After["event_ref_list"])) != 0 {
					t.Fatal("correction did not preserve its reviewed effect", step.After)
				}
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("preparation wrote Gramps records", request)
				}
			}
		})
	}
}

func TestImportPreparationLimitsIncludeReciprocalFamilyWrites(t *testing.T) {
	fake := grampsfake.New(t)
	b := simplePreparationBundle()
	b.Records = append(b.Records, collection.Record{Ref: "family:1", Kind: "family"})
	b.Links = append(b.Links, collection.Link{From: "family:1", To: "person:1", Kind: "father"})
	branch, mapping := preparationFiles(t, fake, b, []importplan.Match{{Source: "person:1", Kind: "person", Action: "create"}, {Source: "family:1", Kind: "family", Action: "create"}}, nil)
	for _, dryRun := range []bool{true, false} {
		for _, cap := range []int{3, 4} {
			prepared, err := prepareCollection(t, fake.Client(), branch, mapping, CollectionPrepareOptions{DryRun: dryRun, Limits: planmodel.PlanLimits{MaxRecordChanges: cap}})
			if (err != nil) != (cap == 3) || prepared.Report.Work == nil || prepared.Report.Work.RecordChanges != 4 {
				t.Fatal("import cap omitted family shell/member/reciprocal writes", cap, dryRun, prepared.Report, err)
			}
			if cap == 3 && prepared.Report.Ready || cap == 4 && prepared.Plan.Limits.MaxRecordChanges != 4 {
				t.Fatal("import cap was not retained or reported", prepared, err)
			}
		}
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("limit preparation wrote records", request)
		}
	}
}

func TestBulkOmissionApprovalBindsAffectedCountsAndContents(t *testing.T) {
	fake := grampsfake.New(t)
	b := simplePreparationBundle()
	b.Diagnostics = []collection.Diagnostic{
		{Code: "unsupported_tag", Ref: "person:1", Severity: "warning", Message: "RIN remains in the bundle"},
		{Code: "unsupported_tag", Ref: "name:1", Severity: "warning", Message: "TYPE remains in the bundle"},
		{Code: "unsupported_tag", Ref: "person:1", Severity: "warning", Message: "REFN remains in the bundle"},
	}
	matches := []importplan.Match{{Source: "person:1", Kind: "person", Action: "create"}}
	branch, mapping := preparationFiles(t, fake, b, matches, nil)
	options := CollectionPrepareOptions{DryRun: true}
	preview, err := prepareCollection(t, fake.Client(), branch, mapping, options)
	hash := preview.Report.ReviewHash
	omissions := preview.Report.ReviewGroups.Omissions
	if err == nil || len(hash) != 64 || len(omissions) != 1 || omissions[0].Code != "source_unsupported_tag" || omissions[0].Count != 2 {
		t.Fatal("unresolved preview lost its hash or distinct affected count", preview.Report, err)
	}
	options.Convert.Accept = []string{"source_unsupported_tag"}
	unbound, err := prepareCollection(t, fake.Client(), branch, mapping, options)
	if err == nil || !strings.Contains(err.Error(), "--expect") || unbound.Report.ReviewHash != hash {
		t.Fatal("code approval was unbound or changed its own review hash", unbound.Report, err)
	}
	options.Expect, options.DryRun = hash, false
	approved, err := prepareCollection(t, fake.Client(), branch, mapping, options)
	if err != nil || approved.Plan.Provenance == nil || approved.Plan.Provenance.ReviewHash != hash || approved.Preview == nil || approved.Preview.ReviewHash != hash {
		t.Fatal("bound code approval failed or lost its provenance", approved, err)
	}
	for _, changes := range []string{"same count, changed content", "more affected records"} {
		t.Run(changes, func(t *testing.T) {
			changed := b
			changed.Diagnostics = append([]collection.Diagnostic{}, b.Diagnostics...)
			if changes == "more affected records" {
				changed.Diagnostics = append(changed.Diagnostics, collection.Diagnostic{Code: "unsupported_tag", Ref: "bundle", Severity: "warning", Message: "Additional omitted field"})
			} else {
				changed.Diagnostics[0].Message = "A different omitted field"
			}
			changedBranch, changedMapping := preparationFiles(t, fake, changed, matches, nil)
			stale, err := prepareCollection(t, fake.Client(), changedBranch, changedMapping, options)
			if err == nil || !strings.Contains(err.Error(), "changed since preview") || stale.Report.ReviewHash == hash || stale.Plan.Provenance != nil {
				t.Fatal("old code approval covered a changed review", stale, err)
			}
		})
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("acknowledgement preparation wrote Gramps", request)
		}
	}
}

func overridePreparationReads(t *testing.T, fake *grampsfake.Server, mode string, historicalReads *atomic.Int32, preparing *atomic.Bool) {
	t.Helper()
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/sources/" && strings.Contains(r.URL.Query().Get("handles"), "historical") {
			read := historicalReads.Add(1)
			if preparing.Load() && mode == "failed comparison" {
				http.Error(w, "comparison read forbidden", http.StatusForbidden)
				return
			}
			if preparing.Load() && read == 3 && mode == "failed correction check" {
				http.Error(w, "final correction check forbidden", http.StatusForbidden)
				return
			}
			if read == 2 && mode == "intervening edit" {
				changed := fake.Record(resource.Sources, "historical")
				changed["title"] = "Intervening research"
				fake.Seed(t, "sources", changed)
			}
		}
		next(w, r)
	})
}
