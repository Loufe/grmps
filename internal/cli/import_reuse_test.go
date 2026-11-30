package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestLaterMediaReuseIncludesOwnerMetadataAndRetainsChangedCaptionAsEvidence(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t)
	old := mustImportPlan(t, prior)
	handle := old.Results["src_media_40"].Handle
	media := fake.Record(resource.Media, handle)
	media["desc"], media["private"], media["unknown"] = "Researched caption", true, "keep"
	fake.Seed(t, "media", media)
	citationHandle := old.Results["src_citation_30"].Handle
	citation := fake.Record(resource.Citations, citationHandle)
	refs := resource.List(citation["media_list"])
	refs[0]["rect"] = []any{10, 20, 30, 40}
	refs[0]["private"], refs[0]["unknown"] = true, "crop metadata"
	fake.Seed(t, "citations", citation)
	beforeRefs := fake.Record(resource.Citations, citationHandle)["media_list"]
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, "UPDATE MultimediaTable SET Caption='Corrected source caption' WHERE MediaID=40;")
	path := saveComparisonMatches(t, base, second, prior)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for i := range mapping.Records {
		match := &mapping.Records[i]
		if match.Source == "media:41" && len(match.ReuseCandidates) != 0 {
			t.Fatal("equal bytes suggested reuse across distinct ownership", match)
		}
		if match.Source != "media:40" {
			continue
		}
		found = true
		if match.Action != "create" || len(match.ReuseCandidates) != 1 {
			t.Fatal("reuse missing or automatically approved", match)
		}
		proposal := match.ReuseCandidates[0]
		owners := resource.List(proposal.Context["owners"])
		if proposal.Handle != handle || !proposal.ReuseAllowed || proposal.OriginalAgrees == nil || !*proposal.OriginalAgrees || proposal.Incoming.Str("label") != "Corrected source caption" || proposal.Previous.Str("label") != "Register scan" || proposal.Record.Str("desc") != "Researched caption" || len(owners) < 1 {
			t.Fatal("source/native context or byte qualification missing", proposal)
		}
		owned := resource.List(owners[0].Obj("record")["media_list"])
		if owned[0].Str("unknown") != "crop metadata" || !reflect.DeepEqual(owned[0]["rect"], fake.Record(resource.Citations, citationHandle)["media_list"].([]any)[0].(map[string]any)["rect"]) {
			t.Fatal("crop ownership context lost", proposal)
		}
		match.Action, match.Ref = "existing", proposal.Handle
	}
	if !found {
		t.Fatal("media mapping missing")
	}
	testcheck.Require(t).Error(os.WriteFile(path, mustJSON(t, mapping), 0600))
	preview := importReview(t, base, "import", "prepare", second, "--mapping", path, "--dry-run")
	args := []string{"import", "prepare", second, "--mapping", path}
	for _, change := range resource.List(preview.Obj("comparison")["changes"]) {
		if change["review_required"] == true {
			args = append(args, "--accept-change", change.Str("key"))
		}
	}
	plan := filepath.Join(t.TempDir(), "reuse.json")
	executeImport(t, base, append(args, "--output", plan)...)
	executeImport(t, base, "reconcile", "apply", plan)
	if len(fake.Records(resource.Media)) != 2 || fake.Record(resource.Media, handle).Str("desc") != "Researched caption" || fake.Record(resource.Media, handle).Str("unknown") != "keep" || len(mustImportPlan(t, plan).Uploads) != 0 {
		t.Fatal("reuse replaced metadata or uploaded duplicate")
	}
	if !reflect.DeepEqual(fake.Record(resource.Citations, citationHandle)["media_list"], beforeRefs) {
		t.Fatal("unchanged source restored or duplicated a manually edited crop")
	}
	assertChangedCaptionEvidence(t, fake, handle)
}

func assertChangedCaptionEvidence(t *testing.T, fake *grampsfake.Server, handle string) {
	t.Helper()
	notes := 0
	for _, ref := range fake.Record(resource.Media, handle)["note_list"].([]any) {
		note := fake.Record(resource.Notes, ref.(string))
		if strings.Contains(note.Obj("text").Str("string"), "Corrected source caption") {
			notes++
			if note["private"] != true {
				t.Fatal("private source evidence became public", note)
			}
		}
	}
	if notes != 1 {
		t.Fatal("changed caption not retained exactly once", notes)
	}
}

func TestReviewedReuseRejectsChangedOwnershipEvidence(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t)
	old := mustImportPlan(t, prior)
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, "UPDATE MultimediaTable SET Caption='Changed label' WHERE MediaID=40;")
	path := saveComparisonMatches(t, base, second, prior)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range mapping.Records {
		if mapping.Records[i].Kind == "citation" {
			mapping.Records[i].Snapshot = nil
		}
		if mapping.Records[i].Source == "media:40" {
			mapping.Records[i].Action, mapping.Records[i].Ref = "existing", old.Results["src_media_40"].Handle
		}
	}
	testcheck.Require(t).Error(os.WriteFile(path, mustJSON(t, mapping), 0600))
	owner := fake.Record(resource.Citations, old.Results["src_citation_30"].Handle)
	owner["page"] = "Fresh research"
	fake.Seed(t, "citations", owner)
	start := len(fake.Requests())
	_, _, err = execute(t, "", append(base, "import", "prepare", second, "--mapping", path, "--dry-run")...)
	if err == nil || !strings.Contains(err.Error(), "reuse ownership/evidence") || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("stale ownership accepted", err)
	}
}
