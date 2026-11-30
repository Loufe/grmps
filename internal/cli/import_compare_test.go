package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func comparisonImport(t *testing.T, statements ...string) (*grampsfake.Server, []string, string, string) {
	t.Helper()
	fake, base := recordServer(t)
	statements = append([]string{rootsmagicfake.TreeShareSupportingFixture}, statements...)
	branch, _ := importFixture(t, statements...)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mapping)
	plan := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--output", plan)
	executeImport(t, base, "reconcile", "apply", plan)
	return fake, base, branch, plan
}

func comparisonChange(t *testing.T, report resource.Object, key string) resource.Object {
	t.Helper()
	for _, change := range resource.List(report.Obj("comparison")["changes"]) {
		if change.Str("key") == key {
			return change
		}
	}
	t.Fatalf("comparison omitted %s: %+v", key, report.Obj("comparison"))
	return nil
}

func saveComparisonMatches(t *testing.T, base []string, branch, prior string) string {
	t.Helper()
	mapping := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--mapping", prior, "--create-unmatched", "--output", mapping)
	return mapping
}

func TestLaterExportMatchingBatchesFreshTargetsWithoutWrites(t *testing.T) {
	t.Parallel()
	fake, base, branch, prior := comparisonImport(t)
	p := mustImportPlan(t, prior)
	executeImport(t, base, "people", "edit", p.Results["src_person_1"].Handle, "--given", "Researched Alice")
	start := len(fake.Requests())
	path := saveComparisonMatches(t, base, branch, prior)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	fresh := false
	for _, match := range mapping.Records {
		if match.Source == "person:1" {
			fresh = match.Snapshot.Obj("primary_name").Str("first_name") == "Researched Alice"
		}
	}
	if !fresh {
		t.Fatal("historical snapshot reused instead of fresh native target")
	}
	batches := 0
	for _, request := range fake.Requests()[start:] {
		if request.Method != "GET" {
			t.Fatal("matching wrote a record", request)
		}
		if request.Path == "/api/metadata/" {
			continue
		}
		if !strings.HasSuffix(request.Path, "/") {
			t.Fatal("existing import target read individually", request)
		}
		if request.Query.Get("handles") != "" {
			batches++
		}
	}
	if batches == 0 {
		t.Fatal("no native target batches")
	}
}

func TestLaterExportIgnoresDownloadTimestampsAndRecomputesSemanticFingerprints(t *testing.T) {
	t.Parallel()
	fake, base, branch, prior := comparisonImport(t)
	p := mustImportPlan(t, prior)
	for i := range p.Provenance.Mappings {
		p.Provenance.Mappings[i].Fingerprint = strings.Repeat("a", 64)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prior, data, 0600); err != nil {
		t.Fatal(err)
	}
	bundle, err := collection.LoadBundle(t.Context(), branch)
	if err != nil {
		t.Fatal(err)
	}
	bundle.Origin.SHA256 = strings.Repeat("b", 64)
	for i := range bundle.Records {
		bundle.Records[i].Raw["UTCModDate"] = 46305.25
		if bundle.Records[i].Kind == "media" {
			bundle.Records[i].Raw["MediaPath"] = `*\new-download_media`
		}
	}
	for i := range bundle.Links {
		if bundle.Links[i].Raw == nil {
			bundle.Links[i].Raw = collection.Row{}
		}
		bundle.Links[i].Raw["UTCModDate"] = 46305.5
	}
	second := filepath.Join(t.TempDir(), "new-download.json")
	if err := writeNewJSON(second, bundle); err != nil {
		t.Fatal(err)
	}
	start := len(fake.Requests())
	mapping := saveComparisonMatches(t, base, second, prior)
	matched, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	for _, match := range matched.Records {
		if match.Action != "existing" || !match.Preserved {
			t.Fatal("download metadata, moved media directory or cached fingerprint proposed a duplicate", match)
		}
	}
	if len(matched.Comparison.RequiredReviews()) != 0 || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("download timestamp became a fact change or write", matched.Comparison)
	}
	for _, change := range matched.Comparison.Changes {
		if change.State != "unchanged" && change.State != "live_changed" {
			t.Fatal("download metadata became a source change", change)
		}
	}
}

func TestImportDiffAndPrepareSeparateCorrectionsFromLiveResearch(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t)
	p := mustImportPlan(t, prior)
	birth := p.Results["src_event_7"].Handle
	executeImport(t, base, "events", "edit", birth, "--date", "1882", "--description", "Later research")
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, "UPDATE EventTable SET Date='D.+18810000..+00000000..' WHERE EventID=7;")
	start := len(fake.Requests())
	diff := importReview(t, base, "import", "diff", second, "--mapping", prior)
	change := comparisonChange(t, diff, "possible_replacement:event:7")
	if change.Str("effect") != "append" || len(resource.List(change["source_changes"])) == 0 || len(resource.List(change["target_changes"])) == 0 || !strings.Contains(change.Str("message"), "separate") {
		t.Fatal("source correction and live research were conflated", change)
	}
	mapping := saveComparisonMatches(t, base, second, prior)
	preview := importReview(t, base, "import", "prepare", second, "--mapping", mapping, "--dry-run")
	comparisonChange(t, preview, "possible_replacement:event:7")
	planPath := filepath.Join(t.TempDir(), "updated-plan.json")
	importReview(t, base, "import", "prepare", second, "--mapping", mapping, "--output", planPath)
	if _, err := os.Stat(planPath); !os.IsNotExist(err) || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("comparison or blocked preparation wrote records/a runnable plan", err)
	}
	matched, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	keys := matched.Comparison.RequiredReviews()
	want := []string{"possible_replacement:citation:30", "possible_replacement:event:7", "possible_replacement:media:40"}
	if !slices.Equal(keys, want) {
		t.Fatalf("unexpected correction cascade reviews %v", keys)
	}
	args := []string{"import", "prepare", second, "--mapping", mapping, "--output", planPath, "--result", "record"}
	for _, key := range want {
		args = append(args, "--accept-change", key)
	}
	raw := executeImport(t, base, args...)
	if raw.Str("version") != strconv.Itoa(planmodel.ReconciliationVersion) || raw.Obj("body").Obj("provenance")["baseline"] == nil {
		t.Fatal("record result omitted saved baseline", raw)
	}
	executeImport(t, base, "reconcile", "check", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	updated := mustImportPlan(t, planPath)
	person := fake.Record(resource.People, p.Results["src_person_1"].Handle)
	if dates.DateText(fake.Record(resource.Events, birth).Obj("date")) != "1882" || person.Str("birth_ref_index") != "0" || len(resource.List(person["event_ref_list"])) != 2 || !slices.Equal(updated.Provenance.ReviewedChanges, want) {
		t.Fatal("reviewed alternate replaced research or lost acknowledgment", person)
	}
	repeatedMapping := saveComparisonMatches(t, base, second, planPath)
	repeatedPath := filepath.Join(t.TempDir(), "repeat.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", repeatedMapping, "--output", repeatedPath)
	repeated := mustImportPlan(t, repeatedPath)
	if len(repeated.Steps)+len(repeated.Families)+len(repeated.Uploads) != 0 {
		t.Fatal("reviewed next-export repeat duplicated records")
	}
}

func TestImportDiffKeepsSourceOmissionsAndSelectionLimitsExplicit(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t)
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, "DELETE FROM EventTable WHERE EventID=9;")
	diff := importReview(t, base, "import", "diff", second, "--mapping", prior)
	absent := comparisonChange(t, diff, "source_absent:event:9")
	if absent.Str("effect") != "retain" || !strings.Contains(absent.Str("message"), "not proof of deletion") {
		t.Fatal("absence inferred deletion", absent)
	}
	mapping := saveComparisonMatches(t, base, second, prior)
	matched, _ := importplan.LoadMapping(t.Context(), mapping)
	if !slices.Equal(matched.Comparison.RequiredReviews(), []string{"source_absent:event:9", "source_changed:family:5"}) {
		t.Fatal("removed association was not separately reviewed", matched.Comparison)
	}
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", mapping, "--accept-change", "source_absent:event:9", "--accept-change", "source_changed:family:5", "--output", planPath)
	start := len(fake.Requests())
	executeImport(t, base, "reconcile", "apply", planPath)
	p := mustImportPlan(t, prior)
	if fake.Record(resource.Events, p.Results["src_event_9"].Handle) == nil || len(resource.List(fake.Record(resource.Families, p.Results["src_family_5"].Handle)["event_ref_list"])) != 1 || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("acknowledgment deleted an absent source claim")
	}
	// Boundary people have deliberately incomplete supporting graphs. They
	// must not be presented as changed facts or deleted family evidence.
	original, err := collection.LoadBundle(t.Context(), second)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, _ := original.Snapshot()
	narrow, err := snapshot.Extract(t.Context(), collection.Selection{People: []string{"person:1"}, MaxPeople: 100})
	if err != nil {
		t.Fatal(err)
	}
	narrowPath := filepath.Join(t.TempDir(), "narrow.json")
	if err := writeNewJSON(narrowPath, narrow); err != nil {
		t.Fatal(err)
	}
	output, _, err := execute(t, "", append(base, "import", "diff", narrowPath, "--mapping", prior)...)
	var report resource.Object
	if decodeErr := jsoninput.Decode([]byte(output), &report); decodeErr != nil {
		t.Fatal(err, decodeErr)
	}
	for _, source := range []string{"person:2", "person:3"} {
		change := comparisonChange(t, report, "outside_selection:"+source)
		if change["review_required"] != false || change["source_changes"] != nil {
			t.Fatal("boundary graph implied a correction", change)
		}
	}
}

func TestImportDiffAdditionAndLiveOnlyChangesNeedNoSourceAcknowledgment(t *testing.T) {
	t.Parallel()
	fake, base, branch, prior := comparisonImport(t)
	p := mustImportPlan(t, prior)
	executeImport(t, base, "people", "edit", p.Results["src_person_1"].Handle, "--given", "Researched Alice")
	before := len(fake.Requests())
	diff := executeImport(t, base, "import", "diff", branch, "--mapping", prior)
	change := comparisonChange(t, diff, "live_changed:person:1")
	if change["review_required"] != false || len(resource.List(change["target_changes"])) == 0 || len(mutations(fake.Requests()[before:])) != 0 {
		t.Fatal("live-only edit was blocked or overwritten", change)
	}
	commandText(t, base, []string{"import", "diff", branch, "--mapping", prior},
		"Source changes", "person:1", "live changed", "Target field changes", "Researched Alice")
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, `INSERT INTO FactTypeTable VALUES(3,'Census');
INSERT INTO EventTable VALUES(10,3,0,1,8,0,'D.+19200000..+00000000..',0,'New census','');`)
	diff = executeImport(t, base, "import", "diff", second, "--mapping", prior)
	if comparisonChange(t, diff, "added:event:10")["review_required"] != false {
		t.Fatal("new fact treated as correction")
	}
	mapping := saveComparisonMatches(t, base, second, prior)
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", mapping, "--output", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	if fake.Record(resource.People, p.Results["src_person_1"].Handle).Obj("primary_name").Str("first_name") != "Researched Alice" {
		t.Fatal("later addition overwrote research")
	}
}

func TestImportCompareRejectsStaleOrInventedReviewsAndChangedComparisonGuards(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t)
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, "UPDATE PersonTable SET Note='Updated qualification' WHERE PersonID=1;")
	mapping := saveComparisonMatches(t, base, second, prior)
	for _, flags := range [][]string{{"--accept-change", "source_changed:person:999"}, {"--accept-change", "source_changed:person:1", "--accept-change", "source_changed:person:1"}} {
		importReview(t, base, append([]string{"import", "prepare", second, "--mapping", mapping, "--dry-run"}, flags...)...)
	}
	// Editing the displayed comparison cannot suppress a recomputed review.
	m, _ := importplan.LoadMapping(t.Context(), mapping)
	m.Comparison.Changes = nil
	data, _ := json.Marshal(m)
	testcheck.Require(t).Error(os.WriteFile(mapping, data, 0600))
	preview := importReview(t, base, "import", "prepare", second, "--mapping", mapping, "--dry-run")
	comparisonChange(t, preview, "source_changed:person:1")
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", mapping, "--accept-change", "source_changed:person:1", "--output", planPath)
	p := mustImportPlan(t, prior)
	executeImport(t, base, "events", "edit", p.Results["src_event_7"].Handle, "--description", "Changed after review")
	start := len(fake.Requests())
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", planPath)...); err == nil {
		t.Fatal("comparison read was not guarded")
	}
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("guard conflict wrote before stopping")
	}
	// A damaged source baseline is not a valid comparison.
	m.Previous.Bundle.Records[0].Label = "Corrupted baseline"
	data, _ = json.Marshal(m)
	testcheck.Require(t).Error(os.WriteFile(mapping, data, 0600))
	if _, _, err := execute(t, "", append(base, "import", "prepare", second, "--mapping", mapping, "--dry-run", "--accept-change", "source_changed:person:1")...); err == nil || !strings.Contains(err.Error(), "baseline") {
		t.Fatal("damaged baseline accepted", err)
	}
}

func TestImportDiffAmbiguousBirthsNeverApproveReplacementIdentity(t *testing.T) {
	t.Parallel()
	_, base, _, prior := comparisonImport(t, `INSERT INTO EventTable VALUES(10,1,0,1,8,0,'D.+18810000..+00000000..',1,'Other birth','');`)
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, `INSERT INTO EventTable VALUES(10,1,0,1,8,0,'D.+18830000..+00000000..',1,'Other birth','');
UPDATE EventTable SET Date='D.+18820000..+00000000..' WHERE EventID=7;`)
	diff := importReview(t, base, "import", "diff", second, "--mapping", prior)
	for _, ref := range []string{"event:7", "event:10"} {
		change := comparisonChange(t, diff, "ambiguous:"+ref)
		if len(resource.List(change["previous"])) != 2 || change["review_required"] != true {
			t.Fatal("duplicate vital claims guessed a replacement", change)
		}
	}
}

func TestImportDiffChangedMediaBytesRequireReviewEvenWithSameCaption(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t)
	_, bundle := importFixture(t, rootsmagicfake.TreeShareSupportingFixture)
	path := filepath.Join(bundle.MediaRoot, "scans", "page.jpg")
	if err := os.WriteFile(path, []byte("new original scan bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	// Re-extract through the CLI so the new original checksum is authoritative.
	refreshed := filepath.Join(t.TempDir(), "refreshed.json")
	executeImport(t, base, "collection", "extract", bundle.Origin.Path, "--person", "person:1", "--ancestors", "1", "--media-root", bundle.MediaRoot, "--output", refreshed)
	diff := importReview(t, base, "import", "diff", refreshed, "--mapping", prior)
	change := comparisonChange(t, diff, "source_changed:media:40")
	proposals := resource.List(change["previous"])
	if len(proposals) != 1 || proposals[0].Obj("reuse")["reuse_allowed"] != false || proposals[0].Obj("reuse").Str("proposed_action") != "create" || proposals[0].Obj("reuse")["original_agrees"] != false {
		t.Fatal("changed originals proposed unsafe reuse", change)
	}
	if !strings.Contains(string(mustJSON(t, change["source_changes"])), "original.sha256") || change["review_required"] != true {
		t.Fatal("changed original bytes disappeared from comparison", change)
	}
	mapping := saveComparisonMatches(t, base, refreshed, prior)
	preview := importReview(t, base, "import", "prepare", refreshed, "--mapping", mapping, "--dry-run")
	if !strings.Contains(string(mustJSON(t, preview["issues"])), "reuse never replaces original bytes") {
		t.Fatal("original mismatch gave no actionable explanation", preview)
	}
	comparisonChange(t, preview, "source_changed:media:40")
	m, _ := importplan.LoadMapping(t.Context(), mapping)
	for i := range m.Records {
		if m.Records[i].Source == "media:40" {
			m.Records[i].Action, m.Records[i].Ref, m.Records[i].Snapshot = "create", "", nil
		}
	}
	data, _ := json.Marshal(m)
	testcheck.Require(t).Error(os.WriteFile(mapping, data, 0600))
	planPath := filepath.Join(t.TempDir(), "new-original.json")
	executeImport(t, base, "import", "prepare", refreshed, "--mapping", mapping, "--accept-change", "source_changed:media:40", "--output", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	old := mustImportPlan(t, prior)
	updated := mustImportPlan(t, planPath)
	if updated.Results["src_media_40"].Handle == old.Results["src_media_40"].Handle || len(fake.Records(resource.Media)) != 3 {
		t.Fatal("reviewed original replacement destroyed an existing upload")
	}
}

func TestImportDiffRenumberedNativeIDsProduceNoCorrectionsOrUploads(t *testing.T) {
	t.Parallel()
	_, base, first, prior := comparisonImport(t)
	original, err := collection.LoadBundle(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	db := rootsmagicfake.New(t, `UPDATE ChildTable SET RelMother=0;
INSERT INTO AncestryTable VALUES(2,0,2,'101:1030:200','200'),(3,0,3,'102:1030:200','200');`, rootsmagicfake.TreeShareSupportingFixture, `
UPDATE PersonTable SET PersonID=PersonID+1000;
UPDATE NameTable SET NameID=NameID+1000,OwnerID=OwnerID+1000;
UPDATE FamilyTable SET FamilyID=FamilyID+1000,FatherID=FatherID+1000,MotherID=MotherID+1000;
UPDATE ChildTable SET RecID=RecID+1000,FamilyID=FamilyID+1000,ChildID=ChildID+1000;
UPDATE FactTypeTable SET FactTypeID=FactTypeID+1000;
UPDATE EventTable SET EventID=EventID+1000,EventType=EventType+1000,OwnerID=OwnerID+1000,PlaceID=PlaceID+1000;
UPDATE PlaceTable SET PlaceID=PlaceID+1000;
UPDATE SourceTable SET SourceID=SourceID+1000;
UPDATE CitationTable SET CitationID=CitationID+1000,SourceID=SourceID+1000;
UPDATE CitationLinkTable SET LinkID=LinkID+1000,CitationID=CitationID+1000,OwnerID=OwnerID+1000;
UPDATE MultimediaTable SET MediaID=MediaID+1000;
UPDATE MediaLinkTable SET LinkID=LinkID+1000,MediaID=MediaID+1000,OwnerID=OwnerID+1000;
UPDATE AncestryTable SET rmID=rmID+1000;
UPDATE URLTable SET LinkID=LinkID+1000,OwnerID=OwnerID+1000;`)
	second := filepath.Join(t.TempDir(), "renumbered.json")
	executeImport(t, base, "collection", "extract", db, "--person", "person:1001", "--ancestors", "1", "--media-root", original.MediaRoot, "--output", second)
	diff := executeImport(t, base, "import", "diff", second, "--mapping", prior)
	if len(resource.List(diff.Obj("comparison")["changes"])) != 0 || diff["ready"] != true {
		t.Fatal("native renumbering looked like corrections", diff)
	}
	mapping := saveComparisonMatches(t, base, second, prior)
	path := filepath.Join(t.TempDir(), "noop.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", mapping, "--output", path)
	p := mustImportPlan(t, path)
	if len(p.Steps)+len(p.Families)+len(p.Uploads) != 0 {
		t.Fatal("renumbered records duplicated data")
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestImportDiffIgnoresExportMetadataAndNormalizedTextBlobEncoding(t *testing.T) {
	t.Parallel()
	_, base, _, prior := comparisonImport(t, `UPDATE NameTable SET Note=CAST(Note AS BLOB);`)
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, `UPDATE NameTable SET Note=CAST(Note AS BLOB);
UPDATE PersonTable SET UniqueID='new-export-local-uuid';`)
	diff := executeImport(t, base, "import", "diff", second, "--mapping", prior)
	if len(resource.List(diff.Obj("comparison")["changes"])) != 0 {
		t.Fatal("unchanged encoded notes became ambiguous corrections", diff)
	}
}

func TestImportDiffReportsMissingTargetsWithActionableReview(t *testing.T) {
	t.Parallel()
	fake, base, branch, prior := comparisonImport(t)
	p := mustImportPlan(t, prior)
	birth := p.Results["src_event_7"].Handle
	executeImport(t, base, "people", "detach-event", p.Results["src_person_1"].Handle, "--event", birth, "--clear-primary")
	executeConfirmedImport(t, base, "events", "delete", birth)
	start := len(fake.Requests())
	diff := importReview(t, base, "import", "diff", branch, "--mapping", prior)
	change := comparisonChange(t, diff, "target_missing:event:7")
	if change["target_missing"] != true || !strings.Contains(change.Str("message"), "live-only evidence") || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("missing target was silently recreated", change)
	}
	mapping := saveComparisonMatches(t, base, branch, prior)
	preview := importReview(t, base, "import", "prepare", branch, "--mapping", mapping, "--dry-run")
	comparisonChange(t, preview, "target_missing:event:7")
	if !strings.Contains(string(mustJSON(t, preview["issues"])), "unresolved mapping event:7") {
		t.Fatal("missing identity gave no review instruction", preview)
	}
}

func TestImportCompareReviewsAChangedTargetMapping(t *testing.T) {
	t.Parallel()
	fake, base, branch, prior := comparisonImport(t)
	other := executeImport(t, base, "events", "create", "--type", "Birth", "--date", "1880", "--result", "record")
	mapping := saveComparisonMatches(t, base, branch, prior)
	m, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Records {
		if m.Records[i].Source == "event:7" {
			m.Records[i].Ref, m.Records[i].Snapshot = other.Str("handle"), nil
		}
	}
	if err := os.WriteFile(mapping, mustJSON(t, m), 0600); err != nil {
		t.Fatal(err)
	}
	start := len(fake.Requests())
	preview := importReview(t, base, "import", "prepare", branch, "--mapping", mapping, "--dry-run")
	change := comparisonChange(t, preview, "target_reassigned:event:7")
	if change.Str("proposed_handle") != other.Str("handle") || len(resource.List(change["previous"])) != 1 || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("target reassignment was hidden or performed without review", change)
	}
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--accept-change", "target_reassigned:event:7", "--dry-run")
}
