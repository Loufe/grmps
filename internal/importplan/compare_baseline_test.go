package importplan

import (
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func TestComparisonBaselineOmitsSharedNativeEvidence(t *testing.T) {
	bundle := collection.Bundle{
		Tables:  []collection.Table{collection.GEDCOMLinesTable([]collection.Row{collection.GEDCOMLinesRow(1, "1 _CUSTOM opaque evidence")})},
		Records: []collection.Record{{Ref: "note:1", Kind: "note", Raw: collection.Row{"GEDCOM": `{"first_line":1,"last_line":1}`}, Note: &collection.Note{Text: "Alex"}}},
	}
	baseline, err := ComparisonBaseline(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if len(baseline.Tables) != 0 || baseline.Records[0].Raw.String("GEDCOM") != "" || baseline.Records[0].Note.Text != "Alex" {
		t.Fatalf("comparison baseline retained native payload or lost interpreted content: %+v", baseline)
	}
	if len(bundle.Tables) != 1 || bundle.Records[0].Raw.String("GEDCOM") == "" {
		t.Fatal("comparison baseline changed the authoritative bundle")
	}
}
