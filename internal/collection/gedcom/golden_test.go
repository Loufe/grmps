package gedcom

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/testutil/golden"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestReadGolden(t *testing.T) {
	root := t.TempDir()
	testcheck.Require(t).Error(os.Mkdir(filepath.Join(root, "scans"), 0700))
	testcheck.Require(t).Error(os.WriteFile(filepath.Join(root, "scans", "page.txt"), []byte("original scan"), 0600))
	s, err := Read(context.Background(), input(t, fixture), collection.ReadOptions{MediaRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	s.Origin.Path, s.MediaRoot = "", ""
	for i := range s.Media {
		if s.Media[i].Path != "" {
			s.Media[i].Path, _ = filepath.Rel(root, s.Media[i].Path)
		}
	}
	golden.JSON(t, "fixture.json", s)
}
