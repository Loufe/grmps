package importplan

import (
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func TestBulkAcknowledgementsRejectOverlappingAndUnknownSelections(t *testing.T) {
	required := []string{"date:event:1", "date:event:2", "source_tag:person:1"}
	for _, accepted := range [][]string{
		{"date", "date:event:1"},
		{"date:event:1", "date"},
		{"date", "date"},
		{"date:event:1", "date:event:1"},
		{"unknown"},
		{"date:*"},
		{"*"},
	} {
		if _, _, err := resolveReviews(required, accepted, "omission/conversion"); err == nil {
			t.Fatal("invalid bulk approval accepted", accepted)
		}
	}
	accepted, bulk, err := resolveReviews(required, []string{"date", "source_tag:person:1"}, "omission/conversion")
	if err != nil || !bulk || len(accepted) != 3 {
		t.Fatal("disjoint code and exact approvals failed", accepted, bulk, err)
	}
}

// Review hashes bind the current bundle version; derived note keys stay stable.
func TestReviewHashesKeepTheirEncoding(t *testing.T) {
	bundle := collection.Bundle{Version: collection.BundleVersion, Origin: collection.Origin{Format: "test", SHA256: "abc"}, Records: []collection.Record{{Ref: "note:1", Kind: "note", Note: &collection.Note{Text: "<b>&</b>"}}}}
	prepared := Prepared{Issues: []Issue{{"date", "event:1", "a <lossy> & date"}}, Operations: []planmodel.Operation{{Type: "note", Key: "n", Input: resource.Object{"text": "x"}}}}
	hash, err := preparationReviewHash(bundle, Mapping{Version: mappingVersion, Records: []Match{{Source: "note:1", Kind: "note", Action: ActionCreate}}}, prepared, PreparationReviews{Omissions: groupReviews(prepared.omissionReviews()), Changes: []ReviewGroup{}})
	if err != nil || hash != "733c356495ab41ab12a04f066dd1031035491675703d70f786c6bb861391621b" {
		t.Fatal(hash, err)
	}
	p := planner{notes: map[string]bool{}, matches: map[string]*Match{}, aliases: map[string]string{}, namePaths: map[string]string{}, s: &collection.Snapshot{}}
	if err := p.addOwnedNote(t.Context(), "note:1", "", resource.Object{"type": "General", "text": resource.Object{"string": "<evidence> & more"}}); err != nil || len(p.operations) != 1 || p.operations[0].Key != "src_note_1_note_f7c32237ac6902ef3927dd419ec91b431a9dfa1ee992bd4b095de36619bda9bd" {
		t.Fatal(p.operations, err)
	}
}
