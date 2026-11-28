package grampsxml

import (
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/testutil/golden"
)

func TestReadGolden(t *testing.T) {
	s, err := Read(t.Context(), write(t, "tree.xml", []byte(fixture)), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.Origin.Path = ""
	golden.JSON(t, "fixture.json", s)
}
