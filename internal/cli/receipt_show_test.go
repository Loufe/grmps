package cli

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/write/native"
)

func TestReceiptShowReadsNativeReceipts(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "import.json")
	receipt, err := native.NewImportReceipt(path, native.ImportPlan{Input: native.ImportInput{Operation: "import", Extension: "gramps", TargetTree: "tree-1"}}, native.ReceiptDispatching)
	if err != nil {
		t.Fatal(err)
	}
	if err := receipt.Create(); err != nil {
		t.Fatal(err)
	}
	summary := executeImport(t, nil, "receipt", "show", path)
	if summary.Str("kind") != "native_import" || summary.Str("receipt") != path || summary["live_checked"] != false || summary.Str("state") != "dispatching" || summary.Str("tree") != "tree-1" || summary.Obj("native").Str("operation") != "import" || summary["intent"] != nil {
		t.Fatal("native receipt summary lost its state", summary)
	}
	full := executeImport(t, nil, "receipt", "show", path, "--result", "record")
	if full.Str("kind") != "native_import" || full.Obj("intent").Obj("input").Str("operation") != "import" {
		t.Fatal("complete native receipt lost its plan", full)
	}
}
