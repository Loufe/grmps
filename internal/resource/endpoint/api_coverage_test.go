package endpoint

import (
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/resource/schema"
)

func TestAPICoverageClassifiesExactlyThePinnedOperations(t *testing.T) {
	pinned := schema.Operations()
	var classified []string
	for _, operation := range APICoverage {
		key := operation.Method + " " + operation.Path
		if slices.Contains(classified, key) {
			t.Errorf("%s is classified twice", key)
		}
		if !slices.Contains([]string{CoverageCommand, CoverageWorkflow, CoverageRaw, CoverageRefused, CoverageServer}, operation.Coverage) || operation.Use == "" {
			t.Errorf("%s has an invalid classification %+v", key, operation)
		}
		if !slices.Contains(pinned, key) {
			t.Errorf("%s is classified but not in the pinned API", key)
		}
		classified = append(classified, key)
	}
	for _, key := range pinned {
		if !slices.Contains(classified, key) {
			t.Errorf("pinned %s is unclassified", key)
		}
	}
}
