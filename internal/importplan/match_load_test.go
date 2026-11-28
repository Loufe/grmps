package importplan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestLoadMappingRequiresCanonicalKindsAndKnownActions(t *testing.T) {
	for _, tc := range []struct {
		name  string
		match Match
		valid bool
	}{
		{"canonical", Match{Source: "person:1", Kind: "person", Action: ActionCreate}, true},
		{"plural kind", Match{Source: "person:1", Kind: "people", Action: ActionCreate}, false},
		{"unknown kind", Match{Source: "x:1", Kind: "widget", Action: ActionOmit}, false},
		{"unknown action", Match{Source: "person:1", Kind: "person", Action: "merge"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapping := Mapping{Version: mappingVersion, Server: "http://localhost/api/", Tree: "test", BundleSHA256: strings.Repeat("a", 64), Records: []Match{tc.match}}
			data, err := resource.Encode(mapping)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "mapping.json")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadMapping(t.Context(), path); (err == nil) != tc.valid {
				t.Fatal(tc.match, err)
			}
		})
	}
}
