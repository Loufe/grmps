package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func TestLaterExportIgnoresContentSharedByPriorDuplicates(t *testing.T) {
	t.Parallel()
	_, base, branch, prior := comparisonImport(t, "INSERT INTO PlaceTable VALUES(9,'Example town',0); UPDATE EventTable SET PlaceID=9 WHERE EventID=9;")
	bundle, err := collection.LoadBundle(t.Context(), branch)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(bundle.Records, func(r collection.Record) bool { return r.Ref == "place:9" }) {
		t.Fatal("fixture omitted the duplicate place")
	}
	bundle.Origin.SHA256 = strings.Repeat("b", 64)
	bundle.Records = slices.DeleteFunc(bundle.Records, func(r collection.Record) bool { return r.Ref == "place:9" })
	bundle.Links = slices.DeleteFunc(bundle.Links, func(l collection.Link) bool { return l.To == "place:9" })
	second := filepath.Join(t.TempDir(), "second.json")
	if err := writeNewJSON(second, bundle); err != nil {
		t.Fatal(err)
	}
	saveComparisonMatches(t, base, second, prior)
}
