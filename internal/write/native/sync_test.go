package native

import (
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func nativeSyncFixture(t *testing.T) ImportPlan {
	t.Helper()
	var original resource.Object
	if err := jsoninput.Decode([]byte(`{"_class":"Person","handle":"one","gramps_id":"I0001","primary_name":{"_class":"Name","first_name":"Original","type":{"_class":"NameType","value":2,"string":""}},"event_ref_list":[],"family_list":[],"parent_family_list":[],"future":{"exact":9007199254740993},"change":10}`), &original); err != nil {
		t.Fatal(err)
	}
	after, _ := resource.Clone(original)
	after.Obj("primary_name")["first_name"] = "Updated"
	return ImportPlan{TreeBefore: []resource.RecordSnapshot{{Type: resource.People, Record: original}}, Transactions: []resource.Object{{"type": "update", "_class": "Person", "handle": "one", "old": map[string]any(original), "new": map[string]any(after)}}}
}

func TestNativeSyncRetainsRawEnumStatesNumbersAndChainedUpdates(t *testing.T) {
	plan := nativeSyncFixture(t)
	secondBefore, _ := resource.Clone(plan.Transactions[0].Obj("new"))
	secondAfter, _ := resource.Clone(secondBefore)
	secondAfter.Obj("primary_name")["first_name"] = "Final"
	plan.Transactions = append(plan.Transactions, resource.Object{"type": "update", "_class": "Person", "handle": "one", "old": map[string]any(secondBefore), "new": map[string]any(secondAfter)})
	final, changes, err := nativeSyncTarget(plan, true)
	if err != nil || len(changes) != 1 || final["people/one"].Record.Obj("future").Str("exact") != "9007199254740993" || final["people/one"].Record.Obj("primary_name").Obj("type").Str("value") != "2" {
		t.Fatal("native transaction projection lost evidence", final, changes, err)
	}
	plan.Transactions = plan.Transactions[:1]
	noop, _ := resource.Clone(plan.TreeBefore[0].Record)
	noop["change"] = plan.Transactions[0].Obj("new")["change"]
	plan.Transactions[0]["new"] = map[string]any(noop)
	if _, changes, err := nativeSyncTarget(plan, true); err != nil || len(changes) != 0 {
		t.Fatal("identical native states not a no-op", changes, err)
	}
}

func TestNativeSyncRejectsStalePartialAndDanglingTransactions(t *testing.T) {
	for _, mode := range []string{"stale_unknown", "partial_old", "partial_new", "missing_class", "dangling_event", "invalid_primary", "reciprocal_family"} {
		t.Run(mode, func(t *testing.T) {
			plan := nativeSyncFixture(t)
			before, _ := resource.Clone(plan.Transactions[0].Obj("old"))
			after := plan.Transactions[0].Obj("new")
			plan.Transactions[0]["old"] = map[string]any(before)
			switch mode {
			case "stale_unknown":
				before.Obj("future")["exact"] = "different"
			case "partial_old":
				delete(before, "future")
			case "partial_new":
				delete(after, "future")
			case "missing_class":
				delete(after.Obj("primary_name"), "_class")
			case "dangling_event":
				after["event_ref_list"] = []any{map[string]any{"_class": "EventRef", "ref": "missing", "role": map[string]any{"_class": "EventRoleType", "value": 1, "string": ""}}}
			case "invalid_primary":
				after["birth_ref_index"] = resource.Object{"not": "number"}
			case "reciprocal_family":
				after["family_list"] = []any{"family"}
				plan.TreeBefore = append(plan.TreeBefore, resource.RecordSnapshot{Type: resource.Families, Record: resource.Object{"handle": "family", "father_handle": "someone_else", "child_ref_list": []any{}}})
			}
			if _, _, err := nativeSyncTarget(plan, true); err == nil {
				t.Fatal("invalid native transaction accepted")
			}
		})
	}
}
