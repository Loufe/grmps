package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

// Stated family and repository types reach the created records without
// review; Unknown states none, so those records get the Unknown default.
func TestGrampsXMLImportWritesFamilyAndRepositoryTypes(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "synthetic.gramps")
	text := `<database xmlns="http://gramps-project.org/xml/1.7.2/">
<people>
  <person handle="_p1" id="I1"><gender>M</gender><name><first>Pat</first><surname>Example</surname></name><parentin hlink="_f1"/><parentin hlink="_f2"/><citationref hlink="_c1"/></person>
  <person handle="_p2" id="I2"><gender>F</gender><name><first>Jo</first><surname>Example</surname></name><parentin hlink="_f1"/></person>
</people>
<families>
  <family handle="_f1" id="F1"><rel type="Civil Union"/><father hlink="_p1"/><mother hlink="_p2"/></family>
  <family handle="_f2" id="F2"><rel type="Unknown"/><father hlink="_p1"/></family>
</families>
<citations><citation handle="_c1" id="C1"><page>Entry 1</page><sourceref hlink="_s1"/></citation></citations>
<sources><source handle="_s1" id="S1"><stitle>Example register</stitle><reporef hlink="_r1"/><reporef hlink="_r2"/></source></sources>
<repositories>
  <repository handle="_r1" id="R1"><rname>Example library</rname><type>Library</type></repository>
  <repository handle="_r2" id="R2"><rname>Example office</rname><type>Unknown</type></repository>
</repositories>
</database>`
	if err := os.WriteFile(file, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(t.TempDir(), "selected.json")
	executeImport(t, base, "collection", "extract", file, "--person", "person:_p1", "--include-spouses", "--output", bundle)
	mapping := filepath.Join(t.TempDir(), "mapping.json")
	executeImport(t, base, "import", "match", bundle, "--create-unmatched", "--output", mapping)
	plan := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", bundle, "--mapping", mapping, "--output", plan)
	executeImport(t, base, "reconcile", "apply", plan)
	types := func(kind resource.Type) []string {
		values := []string{}
		for _, record := range fake.Records(kind) {
			values = append(values, record.Str("type"))
		}
		slices.Sort(values)
		return values
	}
	if families, repositories := types(resource.Families), types(resource.Repositories); !slices.Equal(families, []string{"Civil Union", "Unknown"}) || !slices.Equal(repositories, []string{"Library", "Unknown"}) {
		t.Fatal("family or repository types not written as stated", families, repositories)
	}
}
