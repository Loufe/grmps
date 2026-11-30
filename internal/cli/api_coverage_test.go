package cli

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource/endpoint"
)

func TestAPICoverageNamesExistingCommands(t *testing.T) {
	t.Parallel()
	root := New("test")
	for _, operation := range endpoint.APICoverage {
		if operation.Coverage != endpoint.CoverageCommand && operation.Coverage != endpoint.CoverageWorkflow {
			continue
		}
		cmd, rest, err := root.Find(strings.Fields(operation.Use))
		if err != nil || len(rest) > 0 || cmd == root || !cmd.Runnable() {
			t.Errorf("%s %s names no runnable command %q", operation.Method, operation.Path, operation.Use)
		}
	}
}
