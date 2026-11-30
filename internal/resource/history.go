package resource

import "slices"

// RecordChanges returns a history transaction without its reference rows,
// which every view of a transaction leaves out. Gramps logs each commit's
// reference-map updates in the undo database beside the record changes, and
// the server stores their class as the bare key "7", REFERENCE_KEY, which has
// no class name (gramps-web-api v3.26.1 undodb.py:400); it skips them in its
// own undo check, change count and undo (api/resources/history.py:335,405,434).
func RecordChanges(transaction Object) Object {
	changes, ok := transaction["changes"].([]any)
	if !ok {
		return transaction
	}
	transaction["changes"] = slices.DeleteFunc(changes, func(change any) bool {
		row, _ := change.(map[string]any)
		return Object(row).Str("obj_class") == "7"
	})
	return transaction
}
