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
		if hash, err := Hash(value); err != nil || hash != "de6a7e60add2ffb7e370cb1d08856183d730067dc9ed2ba5aa5b5d621c49a279" {
			t.Fatal("saved plan digest changed", hash, err)
		}
	}
	if hash, err := plan.Merges[0].Pending.ReviewHash(); err != nil || hash != "bf295a035a6b2e06997deb287063f9ff68c95ed6c29a89871c619ed1f0b1bed5" {
		t.Fatal("pending merge review hash changed", hash, err)
	}
}
