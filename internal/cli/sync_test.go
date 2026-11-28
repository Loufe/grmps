package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/native"
)

func TestDesktopSyncQueuedRecoveryNeverReplaysAndPreservesRawNumbers(t *testing.T) {
	t.Parallel()
	base, fixture, file := nativeImportServer(t)
	body := []byte(`[{"type":"update","_class":"Person","handle":"person","old":{"_class":"Person","handle":"person","gramps_id":"I0001","change":1,"primary_name":{"_class":"Name","first_name":"changed"},"future":{"exact":9007199254740993}},"new":{"_class":"Person","handle":"person","gramps_id":"I0001","change":1,"primary_name":{"_class":"Name","first_name":"original"},"future":{"exact":9007199254740993}}}]`)
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	args := append(slices.Clone(base), "sync", "apply", file, "--target-tree", "one", "--baseline", "9007199254740993")
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil {
		t.Fatal(err)
	}
	var review resource.Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &review))
	path := filepath.Join(t.TempDir(), "sync.json")
	out, _, err = execute(t, "", append(args, "--expect", review.Str("review_hash"), "--receipt", path, "--wait=false")...)
	if err != nil {
		t.Fatal(err)
	}
	var result resource.Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &result))
	if result.Str("outcome") != "started" || len(resource.List(result["affected"])) != 1 {
		t.Fatal("queued synchronization lost affected records", result)
	}
	fixture.Mu.Lock()
	fixture.State = "SUCCESS"
	fixture.Mu.Unlock()
	out, _, err = execute(t, "", append(base, "receipt", "verify", path, "--result", "diff")...)
	if err != nil {
		t.Fatal(err)
	}
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &result))
	if result["verified"] != true || result.Obj("result").Obj("verification")["records_match_transactions"] != true || result["diff_complete"] != true || len(resource.List(result["diff"])) != 1 {
		t.Fatal("sync verification failed", result)
	}
	receipt, err := native.ReadImportReceipt(t.Context(), path)
	if err != nil || receipt.Plan.Transactions[0].Obj("new").Obj("future").Str("exact") != "9007199254740993" {
		t.Fatal("receipt lost protocol precision", receipt, err)
	}
	fixture.Mu.Lock()
	defer fixture.Mu.Unlock()
	if fixture.Dispatches != 1 {
		t.Fatal("synchronization replayed", fixture.Dispatches)
	}
}
