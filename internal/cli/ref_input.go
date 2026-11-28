package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/spf13/cobra"
)

// expandReferences replaces each @FILE or @- argument with the references it
// lists, keeping input order and repeated references.
func expandReferences(cmd *cobra.Command, values []string) ([]string, error) {
	refs := make([]string, 0, len(values))
	for _, value := range values {
		if !strings.HasPrefix(value, "@") {
			refs = append(refs, value)
			continue
		}
		if value == "@" {
			return nil, fault.InvalidInput(errors.New("@ needs a file path, or use @- for stdin"))
		}
		data, err := readInput(cmd, value)
		if err != nil {
			return nil, fmt.Errorf("read references from %s: %w", value, err)
		}
		listed := parseReferenceList(string(data))
		if len(listed) == 0 {
			return nil, fault.InvalidInput(fmt.Errorf("%s lists no references", value))
		}
		refs = append(refs, listed...)
	}
	return refs, nil
}

func parseReferenceList(text string) []string {
	refs := []string{}
	for _, line := range strings.Split(text, "\n") {
		for _, field := range strings.Fields(line) {
			if strings.HasPrefix(field, "#") {
				break
			}
			refs = append(refs, field)
		}
	}
	return refs
}
