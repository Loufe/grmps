package contract_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestFilteredExportsContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	parent := s.written(t, "", "people", "create", "--given", "Selected parent")
	child := s.written(t, "", "people", "create", "--given", "Selected child")
	s.command(t, "", "families", "create", "--father", parent.Str("handle"), "--child", child.Str("handle"))
	s.command(t, "", "people", "create", "--given", "Unrelated outsider")
	s.command(t, "", "people", "create", "--given", "Hidden private", "--set", "private=true")
	data := s.run(t, "", "export", "list")
	var exporters []resource.Object
	if err := jsoninput.Decode(data, &exporters); err != nil {
		t.Fatal(err)
	}
	available := map[string]bool{}
	for _, exporter := range exporters {
		available[exporter.Str("extension")] = true
	}
	if !available["ged7"] || !available["csv"] {
		t.Fatal("native GEDCOM 7/CSV discovery missing", exporters)
	}
	dir := t.TempDir()
	gedcom := filepath.Join(dir, "ancestors.ged")
	result := s.command(t, "", "export", "generate", "ged7", "--person-filter", "Ancestors", "--for-person", child.Str("gramps_id"), "--exclude-private", "--output", gedcom)
	ged, err := os.ReadFile(gedcom)
	if err != nil || result["downloaded"] != true || !bytes.Contains(ged, []byte("2 VERS 7.")) || !bytes.Contains(ged, []byte("Selected parent")) || !bytes.Contains(ged, []byte("Selected child")) || bytes.Contains(ged, []byte("Unrelated outsider")) || bytes.Contains(ged, []byte("Hidden private")) {
		t.Fatal("native GEDCOM 7 filters/version incorrect", result, err, string(ged))
	}
	csv := filepath.Join(dir, "people.csv")
	result = s.command(t, "", "export", "generate", "csv", "--exclude-private", "--include-marriages=false", "--include-children=false", "--include-places=false", "--translate-headers=false", "--output", csv)
	tables, err := os.ReadFile(csv)
	if err != nil || result["downloaded"] != true || !bytes.Contains(tables, []byte("Selected parent")) || !bytes.Contains(tables, []byte("Unrelated outsider")) || bytes.Contains(tables, []byte("Hidden private")) {
		t.Fatal("native CSV/privacy filtering incorrect", result, err, string(tables))
	}
}
