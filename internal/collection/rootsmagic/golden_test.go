package rootsmagic

import (
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/testutil/golden"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestReadGolden(t *testing.T) {
	s, err := Read(t.Context(), rootsmagicfake.New(t), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The synthetic database's bytes depend on the SQLite driver, not the adapter.
	s.Origin.Path, s.Origin.SHA256, s.Origin.Bytes = "", "", 0
	golden.JSON(t, "fixture.json", s)
}
