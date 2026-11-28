package write

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestRebaseKnownPersonEffectsPreservesIntentAndRejectsForeignOrOverlappingLists(t *testing.T) {
	for _, scenario := range []string{"indices", "same second", "foreign", "overlapping lists", "prior mismatch"} {
		t.Run(scenario, func(t *testing.T) {
			before := resource.Object{"handle": "p", "gramps_id": "I1", "change": json.Number("1"), "birth_ref_index": json.Number("0"), "family_list": []any{}, "future": "old"}
			after, _ := resource.Clone(before)
			after["note_list"] = []any{"n"}
			nativeBefore := grampsfake.NativeState(resource.People, before)
			stored, _ := resource.Clone(before)
			stored["birth_ref_index"], stored["change"] = json.Number("-1"), json.Number("2")
			if scenario == "same second" {
				stored["change"] = before["change"]
			}
			if scenario == "foreign" {
				stored["future"] = "foreign"
			}
			if scenario == "prior mismatch" {
				nativeBefore["birth_ref_index"] = json.Number("1")
			}
			if scenario == "overlapping lists" {
				stored["family_list"] = []any{"new"}
				after["family_list"] = []any{"other"}
			}
			effect := planmodel.RecordEffect{Type: resource.People, Handle: "p", Before: nativeBefore, After: grampsfake.NativeState(resource.People, stored)}
			fresh, wanted, err := RebaseEffect(before, after, effect)
			if scenario == "indices" || scenario == "same second" {
				if err != nil || fresh.Str("birth_ref_index") != "-1" || wanted.Str("birth_ref_index") != "-1" || !reflect.DeepEqual(resource.HandleValues(wanted, "note_list"), []string{"n"}) {
					t.Fatalf("own native effects not rebased safely %v %v %v", fresh, wanted, err)
				}
			} else if err == nil {
				t.Fatalf("foreign or overlapping edit adopted: %v %v", fresh, wanted)
			}
		})
	}
}
