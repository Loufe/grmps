package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestImportReviewedEvidence(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	bundlePath, bundle := importFixture(t, `
		INSERT INTO CitationTable VALUES
			(31,20,NULL,'Alternate original label','Second indexed extract'),
			(32,20,NULL,'Alternate original label','Second indexed extract');
		UPDATE CitationLinkTable SET CitationID=31 WHERE LinkID=2;
		INSERT INTO CitationLinkTable VALUES(4,32,2,7,3);
		INSERT INTO MediaLinkTable VALUES(3,40,4,31,0,10,90),(4,40,4,32,0,10,90);
		DELETE FROM MediaLinkTable WHERE MediaID=41;
		DELETE FROM MultimediaTable WHERE MediaID=41;
		DELETE FROM CitationLinkTable WHERE OwnerType=1;
		DELETE FROM EventTable WHERE EventID=9;
		DELETE FROM ChildTable;
		DELETE FROM FamilyTable;
	`)
	dir := t.TempDir()
	mapping, reviewPath, planPath := filepath.Join(dir, "matches.json"), filepath.Join(dir, "evidence.json"), filepath.Join(dir, "plan.json")
	executeImport(t, base, "import", "match", bundlePath, "--create-unmatched", "--output", mapping)
	hash, err := importplan.BundleHash(bundle)
	if err != nil {
		t.Fatal(err)
	}
	const locator = "Example register, p. 42, first entry"
	const url = "https://example.invalid/register/42"
	const transcription = "Checked against scan. Alice Example was born in Exampleville."
	review := importplan.EvidenceReview{
		BundleSHA256: hash,
		Citations: map[string]importplan.ReviewedCitation{
			"citation:30": {Page: locator, OriginalURL: url, SameDocument: []string{"citation:31", "citation:32"}},
		},
		Media: map[string]importplan.ReviewedMedia{
			"media:40": {Title: "Example register scan", Date: "1880-03-14", Provenance: "Scan of the original register.", OriginalURL: url, Transcript: transcription},
		},
	}
	if err := writeNewJSON(reviewPath, review); err != nil {
		t.Fatal(err)
	}
	args := []string{"import", "prepare", bundlePath, "--mapping", mapping, "--max-record-changes", "25", "--max-image-uploads", "5"}
	start := len(fake.Requests())
	preview := executeImport(t, base, append(slices.Clone(args), "--evidence", "@"+reviewPath, "--dry-run")...)
	if preview.Obj("citation_aliases").Str("citation:31") != "citation:30" {
		t.Fatal("dry run did not show which citation is shared", preview)
	}
	edited := filepath.Join(dir, "edited-evidence.json")
	mediaReviewBeforeEdit := review.Media["media:40"]
	mediaReview := mediaReviewBeforeEdit
	mediaReview.Transcript += " Additional line."
	review.Media["media:40"] = mediaReview
	if err := writeNewJSON(edited, review); err != nil {
		t.Fatal(err)
	}
	stale := importReview(t, base, append(slices.Clone(args), "--evidence", "@"+edited, "--dry-run", "--expect", preview.Str("review_hash"))...)
	if stale.Str("review_hash") == preview.Str("review_hash") {
		t.Fatal("editing the checked transcript did not invalidate the dry run")
	}
	executeImport(t, base, append(slices.Clone(args), "--evidence", "@"+reviewPath, "--expect", preview.Str("review_hash"), "--output", planPath)...)
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("reviewed preparation wrote to the tree")
	}
	executeImport(t, base, "reconcile", "apply", planPath)
	plan := mustImportPlan(t, planPath)
	assertReviewedImportEvidence(t, fake, plan, review.Citations["citation:30"], mediaReviewBeforeEdit)
	rematch := filepath.Join(dir, "rematch.json")
	executeImport(t, base, "import", "match", bundlePath, "--mapping", planPath, "--output", rematch)
	second := executeImport(t, base, "import", "prepare", bundlePath, "--mapping", rematch, "--dry-run")
	if second.Obj("work").Str("record_changes") != "0" {
		t.Fatal("same snapshot would write again", second)
	}
}

func assertReviewedImportEvidence(t *testing.T, fake *grampsfake.Server, plan planmodel.Reconciliation, reviewedCitation importplan.ReviewedCitation, reviewedMedia importplan.ReviewedMedia) {
	t.Helper()
	citation := fake.Record(resource.Citations, plan.Results["src_citation_30"].Handle)
	media := fake.Record(resource.Media, plan.Results["src_media_40"].Handle)
	if len(fake.Records(resource.Citations)) != 1 || citation.Str("page") != reviewedCitation.Page || !slices.Equal(resource.OriginalURLs(citation), []string{reviewedCitation.OriginalURL}) {
		t.Fatal("shared document did not become one citation with its reviewed locator", citation)
	}
	person := fake.Record(resource.People, plan.Results["src_person_1"].Handle)
	event := fake.Record(resource.Events, plan.Results["src_event_7"].Handle)
	for _, owner := range []resource.Object{person.Obj("primary_name"), event} {
		if !slices.Equal(resource.HandleValues(owner, "citation_list"), []string{citation.Str("handle")}) {
			t.Fatal("citation link to owner was lost", owner)
		}
	}
	links := resource.List(citation["media_list"])
	if len(links) != 1 || links[0].Str("ref") != media.Str("handle") {
		t.Fatal("shared citation lost its media attachment", citation)
	}
	if media.Str("desc") != reviewedMedia.Title || dates.DateText(media.Obj("date")) != reviewedMedia.Date || !slices.Equal(resource.OriginalURLs(media), []string{reviewedMedia.OriginalURL}) {
		t.Fatal("reviewed media metadata missing", media)
	}
	notes := resource.HandleValues(media, "note_list")
	if !slices.ContainsFunc(notes, func(ref string) bool {
		note := fake.Record(resource.Notes, ref)
		return note.Str("type") == "Transcript" && note.Obj("text").Str("string") == reviewedMedia.Transcript
	}) {
		t.Fatal("reviewed transcript missing", media)
	}
	for _, text := range []string{"Transcription", "Second indexed extract"} {
		if !slices.ContainsFunc(resource.HandleValues(citation, "note_list"), func(ref string) bool {
			return strings.Contains(fake.Record(resource.Notes, ref).Obj("text").Str("string"), text)
		}) {
			t.Fatal("original citation evidence missing", text)
		}
	}
	for _, source := range []string{"citation:30", "citation:31", "citation:32"} {
		if !slices.ContainsFunc(plan.ImportIdentities(), func(identity planmodel.ImportIdentity) bool {
			return identity.Source == source && identity.Handle == citation.Str("handle")
		}) {
			t.Fatal("shared citation lost its import identity", source)
		}
	}
}

func TestImportEvidenceBindsCapturedOriginalAndReportsOwners(t *testing.T) {
	t.Parallel()
	bundlePath, bundle := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, `
		INSERT INTO CitationTable VALUES(31,20,NULL,'Same register','');
		INSERT INTO AncestryTable VALUES(102,4,31,'900:9000:200','200');
		UPDATE CitationLinkTable SET CitationID=31 WHERE LinkID=2;
		INSERT INTO MediaLinkTable VALUES(3,40,4,31,0,10,90);
	`)
	hash, err := importplan.BundleHash(bundle)
	if err != nil {
		t.Fatal(err)
	}
	original := bundle.Media[0].SHA256
	caption := importplan.ReviewedMedia{
		Title: "Alice Example baptism", Date: "1880-03-14", Provenance: "Parish register photographed at the archive.",
		OriginalURL: "https://example.invalid/image/opaque-media-key", Transcript: "Author's reading of the entry.",
	}
	captures := []importplan.CapturedImage{
		{ImageID: "OPAQUE-MEDIA-KEY", SHA256: original, Locator: "Example parish, 1880, p. 42, item 2", ReviewedMedia: caption},
		{ImageID: "outside-this-selection", SHA256: original, ReviewedMedia: importplan.ReviewedMedia{
			Title: "Another tree’s copy", Transcript: "Unselected transcript stays in the capture file.",
		}},
	}
	folder := t.TempDir()
	capturePath := filepath.Join(folder, "capture.json")
	if err := writeNewJSON(capturePath, captures); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for i, capture := range captures {
		if err := writeNewJSON(filepath.Join(dir, fmt.Sprintf("%d.json", i)), capture); err != nil {
			t.Fatal(err)
		}
	}
	report := executeImport(t, nil, "import", "evidence", bundlePath, "--capture-dir", dir)
	draft := report.Obj("draft")
	if draft.Str("bundle_sha256") != hash || draft.Obj("media").Obj("media:40").Str("transcript") != caption.Transcript {
		t.Fatal("capture text was lost or bound to the wrong bundle", report)
	}
	citation := draft.Obj("citations").Obj("citation:30")
	sameDocument, _, _ := citation.HandlesField("same_document")
	if citation.Str("page") != captures[0].Locator || !slices.Equal(sameDocument, []string{"citation:31"}) {
		t.Fatal("same original citations did not appear as a draft group", report)
	}
	images := resource.List(report["images"])
	unmatched := resource.List(report["unmatched"])
	if len(images) != 2 || len(resource.List(images[0]["citations"])) != 2 ||
		len(unmatched) != 1 || unmatched[0].Str("image_id") != captures[1].ImageID ||
		unmatched[0].Str("transcript") != "" || len(draft.Obj("media")) != 1 {
		t.Fatal("inventory did not keep the unselected capture as a summary", report)
	}

	changedPath := filepath.Join(folder, "distinct-citations.json")
	for i, record := range bundle.Records {
		if record.Ref == "citation:31" {
			bundle.Records[i].Fields = nil
		}
	}
	if err := writeNewJSON(changedPath, bundle); err != nil {
		t.Fatal(err)
	}
	distinct := executeImport(t, nil, "import", "evidence", changedPath, "--capture", "@"+capturePath)
	if len(distinct.Obj("draft").Obj("citations")) != 0 {
		t.Fatal("different documents must not be grouped by shared scan alone", distinct)
	}

	for _, invalid := range []struct {
		input   string
		message string
	}{
		{`[{"image_id":"opaque-media-key","sha256":"` + strings.Repeat("0", 64) + `"}]`, "disagree"},
		{`[{"sha256":"` + original + `"}]`, "matches both"},
		{`[{"image_id":"opaque-media-key"},{"image_id":"opaque-media-key"}]`, "multiple captures"},
	} {
		_, _, err := execute(t, "", "import", "evidence", bundlePath, "--capture", invalid.input)
		if err == nil || !strings.Contains(err.Error(), invalid.message) {
			t.Errorf("malformed capture did not fail closed (%s): %v", invalid.message, err)
		}
	}
}
