package merge

import (
	"bytes"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// TestMergePlansKeepTheirBytesAndReviewHashes pins reviewed duplicate and tag
// merges: decoding and encoding them again reproduces their bytes and review
// hashes.
func TestMergePlansKeepTheirBytesAndReviewHashes(t *testing.T) {
	duplicates := []byte(`{"type":"notes","server":"https://gramps.example.invalid","tree":"tree","selection":[{"members":["N1","N2"]}],"skip_blocked":false,"groups":[{"key":"k","survivor":{"handle":"n1"},"others":[{"handle":"n2"}],"merges":[{"type":"notes","server":"https://gramps.example.invalid","tree":"tree","survivor":{"handle":"n1"},"other":{"handle":"n2"},"incoming":[{"type":"people","record":{"handle":"p1"},"survivor_paths":[],"other_paths":["note_list"]}],"discarded_fields":[],"blockers":[],"arguments":{}}],"notes":[],"blockers":[],"record_changes":3}],"skipped":[]}` + "\n")
	tags := []byte(`{"server":"https://gramps.example.invalid","tree":"tree","survivor":{"handle":"t1"},"other":{"handle":"t2"},"moves":[{"type":"people","before":{"handle":"p1","tag_list":["t2"]},"after":{"handle":"p1","tag_list":["t1"]}}]}` + "\n")
	var duplicatePlan DuplicatePlan
	var tagPlan TagPlan
	for _, tc := range []struct {
		data []byte
		plan interface{ ReviewHash() (string, error) }
		want string
	}{
		{duplicates, &duplicatePlan, "5d171f9004b0f4e1046629849f5cefeb5f5b54261fc4e78f5b6bfd88a32f4b4e"},
		{tags, &tagPlan, "56efe72bc028dcee07e7c61707fe947be25f87f2617b29e7a487e074f9dff827"},
	} {
		if err := jsoninput.DecodeStrict(tc.data, tc.plan); err != nil {
			t.Fatal(err)
		}
		if again, err := resource.Encode(tc.plan); err != nil || !bytes.Equal(again, tc.data) {
			t.Fatalf("merge plan did not round-trip to identical bytes:\n%s %v", again, err)
		}
		if hash, err := tc.plan.ReviewHash(); err != nil || hash != tc.want {
			t.Fatal("merge review hash changed", hash, err)
		}
	}
	if steps := duplicatePlan.Steps(); len(steps) != 1 || steps[0].Type != resource.Notes {
		t.Fatalf("duplicate steps %+v", steps)
	}
}
