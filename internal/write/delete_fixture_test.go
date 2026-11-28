package write

import (
	"bytes"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// TestDeletePlanKeepsItsBytesAndReviewHash pins a reviewed deletion: decoding
// and encoding it again reproduces its bytes and review hash.
func TestDeletePlanKeepsItsBytesAndReviewHash(t *testing.T) {
	data := []byte(`{"type":"notes","server":"https://gramps.example.invalid","tree":"tree","records":[{"record":{"gramps_id":"N1","handle":"n1"},"incoming":[{"type":"person","handle":"p1","gramps_id":"I1","paths":["note_list[0]"]}]}]}` + "\n")
	var plan DeletePlan
	if err := jsoninput.DecodeStrict(data, &plan); err != nil {
		t.Fatal(err)
	}
	if again, err := resource.Encode(plan); err != nil || !bytes.Equal(again, data) {
		t.Fatalf("delete plan did not round-trip to identical bytes:\n%s %v", again, err)
	}
	if hash, err := plan.ReviewHash(); err != nil || hash != "8e6072c4971a204296fdc5ee0d67986b10cf30a4182947dac9cedaae28b13a31" {
		t.Fatal("delete review hash changed", hash, err)
	}
}
