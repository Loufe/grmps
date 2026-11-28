package contract_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

func TestNativeDesktopTransactionSyncContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Before synchronization")
	child := s.written(t, "", "people", "create", "--given", "Child")
	s.command(t, "", "families", "create", "--father", person.Str("handle"), "--child", child.Str("handle"))
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1867-07-01", "--to", "person:"+person.Str("handle"), "--primary", "birth")
	status := s.command(t, "", "sync", "status")
	baseline, tree := status.Obj("snapshot").Str("transaction"), status.Str("tree")
	original, err := endpoint.NativeRawRecord(t.Context(), s.client, resource.People, s.stored(t, resource.People, person.Str("handle")))
	if err != nil {
		t.Fatal(err)
	}
	after, _ := resource.Clone(original)
	after.Obj("primary_name")["first_name"] = "After synchronization"
	file, receipt := filepath.Join(t.TempDir(), "transactions.json"), filepath.Join(t.TempDir(), "receipt.json")
	body, err := resource.Encode([]resource.Object{{"type": "update", "_class": "Person", "handle": person.Str("handle"), "old": map[string]any(original), "new": map[string]any(after)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	preview := s.command(t, "", "sync", "apply", file, "--target-tree", tree, "--baseline", baseline, "--dry-run")
	if preview.Obj("changes").Str("changed_records") != "1" {
		t.Fatal("native transaction not reviewed", preview)
	}
	result := s.command(t, "", "sync", "apply", file, "--target-tree", tree, "--baseline", baseline, "--expect", preview.Str("review_hash"), "--receipt", receipt)
	if result["verified"] != true || result.Obj("result").Obj("verification")["records_match_transactions"] != true || s.stored(t, resource.People, person.Str("handle")).Obj("primary_name").Str("first_name") != "After synchronization" {
		t.Fatal("synchronization unverified", result)
	}
	changes := s.command(t, "", "sync", "changes", "--after-id", baseline, "--limit", "0", "--page-size", "1")
	if changes["complete"] != true || changes.Str("baseline_candidate") != result.Obj("result").Obj("verification").Str("baseline_after") || changes.Str("count") != "1" {
		t.Fatal("native sync change interval incorrect", changes)
	}
	if s.command(t, "", "receipt", "verify", receipt)["verified"] != true {
		t.Fatal("verified synchronization receipt failed recovery")
	}
	// Replaying an already matching native state must not create a transaction.
	current, err := endpoint.NativeRawRecord(t.Context(), s.client, resource.People, s.stored(t, resource.People, person.Str("handle")))
	if err != nil {
		t.Fatal(err)
	}
	body, _ = resource.Encode([]resource.Object{{"type": "update", "_class": "Person", "handle": person.Str("handle"), "old": map[string]any(current), "new": map[string]any(current)}})
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	newBaseline := result.Obj("result").Obj("verification").Str("baseline_after")
	preview = s.command(t, "", "sync", "apply", file, "--target-tree", tree, "--baseline", newBaseline, "--dry-run")
	noop := s.command(t, "", "sync", "apply", file, "--target-tree", tree, "--baseline", newBaseline, "--expect", preview.Str("review_hash"), "--receipt", filepath.Join(t.TempDir(), "noop.json"))
	if noop.Str("outcome") != "unchanged" || noop.Obj("result")["no_dispatch"] != true {
		t.Fatal("equal desktop transaction dispatched", noop)
	}
}
