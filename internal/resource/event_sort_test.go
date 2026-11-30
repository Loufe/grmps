package resource

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestEventSortingPreservesDuplicateEvidenceSelectionsUnknownsAndTies(t *testing.T) {
	var record Object
	if err := jsoninput.Decode([]byte(`{"birth_ref_index":0,"death_ref_index":2,"event_ref_list":[{"ref":"birth","role":"Primary","private":true,"future":{"exact":9007199254740993}},{"ref":"earlier","role":"Primary","note_list":["evidence"]},{"ref":"death","role":"Primary"},{"ref":"birth","role":"Witness","attribute_list":[{"type":"Detail","value":"Different evidence"}]},{"ref":"undated","role":"Unknown"}]}`), &record); err != nil {
		t.Fatal(err)
	}
	original, _ := Clone(record)
	events := map[string]Object{}
	for _, value := range []string{`{"handle":"birth","date":{"sortval":200}}`, `{"handle":"earlier","date":{"sortval":100}}`, `{"handle":"death","date":{"sortval":300}}`, `{"handle":"undated","date":{"sortval":0}}`} {
		var event Object
		testcheck.Require(t).Error(jsoninput.Decode([]byte(value), &event))
		events[event.Str("handle")] = event
	}
	order, err := SortEventReferences(record, events, false)
	if err != nil || !reflect.DeepEqual(order, []int{1, 0, 3, 2, 4}) || record.Str("birth_ref_index") != "1" || record.Str("death_ref_index") != "3" {
		t.Fatal("native selections or stable ties changed", order, record, err)
	}
	for i, old := range order {
		if !reflect.DeepEqual(List(record["event_ref_list"])[i], List(original["event_ref_list"])[old]) {
			t.Fatal("reference evidence changed")
		}
	}
	record, _ = Clone(original)
	record["birth_ref_index"] = original["death_ref_index"]
	record["death_ref_index"] = original["birth_ref_index"]
	order, err = SortEventReferences(record, events, true)
	if err != nil || !reflect.DeepEqual(order, []int{2, 0, 3, 1, 4}) {
		t.Fatal("descending dated order or unknown placement incorrect", order, err)
	}
}

func TestEventSortingRetainsUnsetPrimaryAndRejectsMissingEventsOrInvalidIndices(t *testing.T) {
	for _, mode := range []string{"unset", "missing", "bad_index"} {
		t.Run(mode, func(t *testing.T) {
			var record Object
			testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"late","role":"Primary"},{"ref":"early","role":"Primary"}]}`), &record))
			events := map[string]Object{}
			for _, value := range []string{`{"handle":"late","date":{"sortval":200}}`, `{"handle":"early","date":{"sortval":100}}`} {
				var event Object
				testcheck.Require(t).Error(jsoninput.Decode([]byte(value), &event))
				events[event.Str("handle")] = event
			}
			if mode == "missing" {
				delete(events, "early")
			}
			if mode == "bad_index" {
				record["birth_ref_index"] = "99"
			}
			_, err := SortEventReferences(record, events, false)
			if mode != "unset" && err == nil {
				t.Fatal("invalid sort accepted")
			}
			if mode == "unset" && (err != nil || record.Str("birth_ref_index") != "-1" || record.Str("death_ref_index") != "-1") {
				t.Fatal("unset selection changed", record, err)
			}
		})
	}
}
