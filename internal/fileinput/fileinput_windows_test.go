package fileinput

import (
	"io"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestOpenInputDoesNotBlockStatePublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := atomicfile.Replace(path, atomicfile.Bytes([]byte("prepared"))); err != nil {
		t.Fatal(err)
	}
	reader, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(reader.Close()) }()
	if err := atomicfile.Replace(path, atomicfile.Bytes([]byte("checkpoint"))); err != nil {
		t.Fatal("input reader blocked publication", err)
	}
	if data, err := io.ReadAll(reader); err != nil || string(data) != "prepared" {
		t.Fatal("open input changed during publication", string(data), err)
	}
}
