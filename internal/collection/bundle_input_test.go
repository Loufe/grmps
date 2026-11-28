package collection

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundleValidatesNestedRawJSONAndKeepsExactValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bundle.json")
	valid := `{"version":6,"origin":{"sha256":"` + strings.Repeat("0", 64) + `"},"selection":{"people":["person:1"],"max_people":1},"selected":["person:1"],"records":[{"ref":"person:1","kind":"person","label":"Example","person":{"gender":"unknown"},"raw":{"future":9007199254740993,"blob":{"blob_base64":"AA=="}}}]}`
	for _, body := range []string{
		valid,
		strings.Replace(valid, `"version":6`, `"version":5`, 1),
		strings.Replace(valid, `"version":6`, `"version":0,"version":6`, 1),
		strings.Replace(valid, `"future":9007199254740993`, `"future":0,"future":9007199254740993`, 1),
		strings.Replace(valid, "Example", "Example\xff", 1),
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		bundle, err := LoadBundle(t.Context(), path)
		if body != valid {
			if err == nil {
				t.Fatal("bundle accepted malformed or unsupported input")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		raw := bundle.Records[0].Raw
		if raw.Integer("future") != 9007199254740993 || raw["blob"] != (Blob{Base64: "AA=="}) {
			t.Fatal("native values changed", raw)
		}
	}
	var row Row
	if err := json.Unmarshal([]byte(`{"future":0,"future":1}`), &row); err == nil {
		t.Fatal("standalone raw row accepted duplicate fields")
	}
}
