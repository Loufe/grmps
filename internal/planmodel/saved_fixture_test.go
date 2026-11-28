package planmodel

import (
	"bytes"
	"os"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// TestSavedPlanFixtureKeepsItsBytesAndHashes pins a saved plan holding every
// record kind field: decoding and encoding it again must reproduce the file,
// its digest and the review hash of its pending merge.
func TestSavedPlanFixtureKeepsItsBytesAndHashes(t *testing.T) {
	data, err := os.ReadFile("testdata/saved_plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var plan Reconciliation
	if err := jsoninput.DecodeStrict(data, &plan); err != nil {
		t.Fatal(err)
	}
	clone, err := plan.Clone()
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []Reconciliation{plan, clone} {
		again, err := resource.Encode(value)
		if err != nil || !bytes.Equal(again, data) {
			t.Fatalf("saved plan did not round-trip to identical bytes:\n%s %v", again, err)
		}
		if hash, err := Hash(value); err != nil || hash != "fc54809aba6c4397f55edd627214340b5a9e987aa00ede93d7161290eb7c7081" {
			t.Fatal("saved plan digest changed", hash, err)
		}
	}
	if hash, err := plan.Merges[0].Pending.ReviewHash(); err != nil || hash != "32fc2551544dafdf6fbee7a62b9a8fbbea8f421e8891229b7309d2b533135fd3" {
		t.Fatal("pending merge review hash changed", hash, err)
	}
}
