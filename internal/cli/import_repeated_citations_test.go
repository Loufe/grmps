package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestImportSharesRepeatedCitations(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	// Citation 31 repeats citation 30 for another fact, as TreeShare stores one
	// copy per fact; citation 32 differs only in its text and stays separate.
	bundlePath, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, `
		INSERT INTO CitationTable SELECT 31, SourceID, Fields, CitationName, ActualText FROM CitationTable WHERE CitationID=30;
		INSERT INTO CitationTable SELECT 32, SourceID, Fields, CitationName, 'Other transcription' FROM CitationTable WHERE CitationID=30;
		UPDATE CitationLinkTable SET CitationID=31 WHERE LinkID=2;
		DELETE FROM CitationLinkTable WHERE LinkID=3;
		INSERT INTO CitationLinkTable VALUES(4,32,2,7,3);
		INSERT INTO MediaLinkTable VALUES(3,40,4,31,0,10,90),(4,40,4,32,0,10,90);
		INSERT INTO URLTable VALUES(2,4,31,'Original','https://example.invalid/entry'),(3,4,32,'Original','https://example.invalid/entry');
		INSERT INTO AncestryTable VALUES(102,4,31,'900:9000:200','200'),(103,4,32,'900:9000:200','200');
		DELETE FROM MediaLinkTable WHERE MediaID=41;
		DELETE FROM MultimediaTable WHERE MediaID=41;
		DELETE FROM EventTable WHERE EventID=9;
		DELETE FROM ChildTable;
		DELETE FROM FamilyTable;
	`)
	dir := t.TempDir()
	mapping, planPath := filepath.Join(dir, "matches.json"), filepath.Join(dir, "plan.json")
	executeImport(t, base, "import", "match", bundlePath, "--create-unmatched", "--output", mapping)
	args := []string{"import", "prepare", bundlePath, "--mapping", mapping}
	preview := executeImport(t, base, append(slices.Clone(args), "--dry-run")...)
	if aliases := preview.Obj("citation_aliases"); len(aliases) != 1 || aliases.Str("citation:31") != "citation:30" {
		t.Fatal("dry run did not share only the exact repeat", preview)
	}
	executeImport(t, base, append(slices.Clone(args), "--expect", preview.Str("review_hash"), "--output", planPath)...)
	executeImport(t, base, "reconcile", "apply", planPath)
	plan := mustImportPlan(t, planPath)
	differing := plan.Results["src_citation_32"].Handle
	if len(fake.Records(resource.Citations)) != 2 || differing == plan.Results["src_citation_30"].Handle {
		t.Fatal("repeated citation was not shared or a differing citation was merged", fake.Records(resource.Citations))
	}
	citation := fake.Record(resource.Citations, plan.Results["src_citation_30"].Handle)
	person := fake.Record(resource.People, plan.Results["src_person_1"].Handle)
	event := fake.Record(resource.Events, plan.Results["src_event_7"].Handle)
	if !slices.Equal(resource.HandleValues(person.Obj("primary_name"), "citation_list"), []string{citation.Str("handle")}) || !slices.Equal(resource.HandleValues(event, "citation_list"), []string{citation.Str("handle"), differing}) {
		t.Fatal("an owner lost its link to the shared or the differing citation", person, event)
	}
	if len(resource.List(citation["media_list"])) != 1 {
		t.Fatal("shared citation repeated its media attachment", citation)
	}
	texts := []string{}
	for _, ref := range resource.HandleValues(citation, "note_list") {
		text := fake.Record(resource.Notes, ref).Obj("text").Str("string")
		if slices.Contains(texts, text) {
			t.Fatal("shared citation repeated a note", text)
		}
		texts = append(texts, text)
	}
	if !slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, "900:9000:200") }) {
		t.Fatal("shared citation lost its TreeShare key", texts)
	}
}
