package reconcile

import (
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestReconciliationRetainsMediaOrderWithoutIgnoringMetadata(t *testing.T) {
	var original resource.Object
	if err := jsoninput.Decode([]byte(`{"handle":"p","change":1,"media_list":[{"ref":"a","private":true,"future":9007199254740993},{"ref":"b","rect":[1,2,3,4]}],"future":{"keep":true}}`), &original); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"reorder", "crop", "privacy", "unknown", "added", "missing", "other edit", "other field", "stamp only", "events"} {
		t.Run(mode, func(t *testing.T) {
			live, _ := resource.Clone(original)
			refs := resource.List(live["media_list"])
			live["media_list"] = []any{map[string]any(refs[1]), map[string]any(refs[0])}
			live["change"] = 2
			switch mode {
			case "crop":
				refs[1]["rect"] = []any{2, 2, 3, 4}
			case "privacy":
				refs[0]["private"] = false
			case "unknown":
				refs[0]["future"] = "edited"
			case "added":
				live["media_list"] = append(live["media_list"].([]any), map[string]any{"ref": "new"})
			case "missing":
				live["media_list"] = live["media_list"].([]any)[:1]
			case "other edit":
				live.Obj("future")["keep"] = false
			case "other field":
				live["added"] = true
			case "stamp only":
				live["media_list"] = original["media_list"]
			case "events":
				live["event_ref_list"] = []any{map[string]any{"ref": "vital", "role": "Primary"}}
			}
			field, err := reconciliationSnapshotDifference(original, live, false)
			if err != nil || (field == "") != (mode == "reorder") {
				t.Fatal("gallery comparison accepted a substantive edit or rejected ordering", mode, field, err)
			}
			if mode != "reorder" {
				return
			}
			after, _ := resource.Clone(original)
			after["media_list"] = append(slices.Clone(after["media_list"].([]any)), map[string]any{"ref": "new", "private": false})
			after["description"] = "imported evidence"
			ordered, changed, err := preservePendingMediaOrder(original, after, live)
			actual := resource.List(ordered["media_list"])
			if err != nil || !changed || len(actual) != 3 || actual[0].Str("ref") != "b" || actual[1].Str("ref") != "a" || actual[2].Str("ref") != "new" || actual[1].Str("future") != "9007199254740993" || ordered.Str("description") != "imported evidence" || resource.List(after["media_list"])[0].Str("ref") != "a" {
				t.Fatal("pending import lost ordering, metadata, new evidence or original snapshots", ordered, changed, err)
			}
		})
	}
}
