package output

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/resource"
)

// Gramps history transactions render with their time, user and description.
// Change rows read without records (history list) become counts per action
// and record class; rows carrying the records before and after (history get)
// list each record's changed fields. JSON keeps the native rows.

// transactionActions follow Gramps TXNADD, TXNUPD and TXNDEL (gen/db/txn.py).
var transactionActions = []string{"added", "updated", "deleted"}

func isTransaction(value map[string]any) bool {
	_, changes := value["changes"].([]any)
	_, connection := value["connection"].(map[string]any)
	_, undo := value["undo"].(bool)
	return changes && connection && undo
}

func transactionView(transaction map[string]any) map[string]any {
	view := map[string]any{"id": transaction["id"], "description": transaction["description"], "time": epochText(transaction["timestamp"])}
	if user, ok := transaction["connection"].(map[string]any)["user"].(map[string]any); ok {
		view["user"] = user["name"]
	}
	if transaction["undo"] == true {
		view["undo"] = true
	}
	rows := transaction["changes"].([]any)
	if !slices.ContainsFunc(rows, func(row any) bool {
		object, _ := row.(map[string]any)
		return object["old_data"] != nil || object["new_data"] != nil
	}) {
		view["changes"] = changeCounts(rows)
		return view
	}
	records := make([]any, len(rows))
	for i, row := range rows {
		object, _ := row.(map[string]any)
		records[i] = changedRecord(object)
	}
	view["changes"] = records
	return view
}

// changeCounts summarizes change rows, such as "added Event ×2, updated Person".
func changeCounts(rows []any) string {
	type group struct {
		action int
		class  string
	}
	counts := map[group]int{}
	for _, row := range rows {
		object, _ := row.(map[string]any)
		class, _ := object["obj_class"].(string)
		counts[group{transactionAction(object["trans_type"]), class}]++
	}
	groups := slices.SortedFunc(maps.Keys(counts), func(a, b group) int {
		return cmp.Or(cmp.Compare(a.action, b.action), cmp.Compare(a.class, b.class))
	})
	parts := make([]string, len(groups))
	for i, group := range groups {
		parts[i] = actionText(group.action) + " " + group.class
		if counts[group] > 1 {
			parts[i] += fmt.Sprintf(" ×%d", counts[group])
		}
	}
	return strings.Join(parts, ", ")
}

func changedRecord(row map[string]any) map[string]any {
	before, _ := row["old_data"].(map[string]any)
	after, _ := row["new_data"].(map[string]any)
	class, _ := row["obj_class"].(string)
	record := map[string]any{"type": strings.TrimSpace(class + " " + actionText(transactionAction(row["trans_type"])))}
	if id := cmp.Or(after["gramps_id"], before["gramps_id"]); id != nil {
		record["gramps_id"] = id
	}
	// A missing side, an add's old state or a delete's new one, reads as {}.
	if len(before) > 0 && len(after) > 0 {
		fields := []any{}
		for _, change := range resource.Changes(before, after) {
			change["label"] = change["field"]
			delete(change, "field")
			for _, side := range []string{"from", "to"} {
				// Text views drop empty values; a change to or from one stays visible.
				if change[side] == "" {
					change[side] = `""`
				}
			}
			fields = append(fields, map[string]any(change))
		}
		record["fields"] = fields
	}
	return record
}

// transactionAction returns the index of a native transaction type, or -1.
func transactionAction(value any) int {
	number, _ := value.(json.Number)
	action, err := number.Int64()
	if err != nil || action < 0 || action >= int64(len(transactionActions)) {
		return -1
	}
	return int(action)
}

func actionText(action int) string {
	if action < 0 {
		return "unknown change"
	}
	return transactionActions[action]
}

// epochText renders a server timestamp in seconds since the epoch as UTC.
func epochText(value any) any {
	number, _ := value.(json.Number)
	seconds, err := number.Float64()
	if err != nil {
		return value
	}
	whole, fraction := math.Modf(seconds)
	return time.Unix(int64(whole), int64(fraction*1e9)).UTC().Format(time.DateTime) + " UTC"
}
