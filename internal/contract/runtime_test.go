package contract_test

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/write"
)

func testWriteRuntime(t *testing.T, writer gramps.Writer) write.Runtime {
	t.Helper()
	return write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
}
