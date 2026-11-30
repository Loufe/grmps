package write

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// TransactionEffects reads the transaction a typed write returned: each
// record's first old and last new native state. Gramps Web API builds it from
// the committed DbTxn (gramps-web-api v3.26.1 api/resources/util.py:1968
// transaction_to_json, returned by api/resources/base.py:346,373,719 delete,
// put and post), so
// it is the record of what was stored, including server side effects such as
// family member links and birth/death indexes. A body that is not such a
// transaction leaves the write unresolved.
func TransactionEffects(body []byte) ([]planmodel.RecordEffect, error) {
	var rows []resource.Object
	if err := jsoninput.DecodeStrict(body, &rows); err != nil {
		return nil, fmt.Errorf("invalid native transaction response: %w", err)
	}
	if len(rows) == 0 {
		return nil, errors.New("native write returned an empty transaction")
	}
	effects := []planmodel.RecordEffect{}
	indexes := effectIndex{}
	for i, transaction := range rows {
		kind, before, after, err := NativeTransaction(transaction, i)
		if err != nil {
			return nil, err
		}
		effects = indexes.add(effects, planmodel.RecordEffect{Type: kind, Handle: transaction.Str("handle"), Before: before, After: after})
	}
	return effects, nil
}

// ValidNativeHandle permits a handle that fits one raw-endpoint path segment.
func ValidNativeHandle(handle string) bool {
	return handle != "" && handle != "." && handle != ".." && !strings.ContainsAny(handle, "/\\\x00\r\n")
}

// NativeTransaction checks one transaction's identity and that its old/new
// states match its action.
func NativeTransaction(transaction resource.Object, i int) (resource.Type, resource.Object, resource.Object, error) {
	kind, found := resource.Find(strings.ToLower(transaction.Str("_class")))
	handle, action := transaction.Str("handle"), transaction.Str("type")
	if !found || transaction.Str("_class") != resource.Class(kind) || !ValidNativeHandle(handle) {
		return resource.Type{}, nil, nil, fmt.Errorf("transaction %d needs an exact native _class and handle", i)
	}
	before, after := transaction.Obj("old"), transaction.Obj("new")
	_, oldExists := transaction["old"]
	_, newExists := transaction["new"]
	if !oldExists || !newExists || transaction["old"] != nil && before == nil || transaction["new"] != nil && after == nil {
		return kind, nil, nil, fmt.Errorf("transaction %d requires old/new native states or null", i)
	}
	if action == "add" && (before != nil || after == nil) || action == "update" && (before == nil || after == nil) || action == "delete" && (before == nil || after != nil) || action != "add" && action != "update" && action != "delete" {
		return kind, nil, nil, fmt.Errorf("transaction %d old/new states do not match its action", i)
	}
	for _, state := range []resource.Object{before, after} {
		if state != nil && (state.Str("handle") != handle || state.Str("_class") != resource.Class(kind)) {
			return kind, nil, nil, fmt.Errorf("transaction %d native state identity differs", i)
		}
	}
	return kind, before, after, nil
}

// validateSubmittedTransaction checks the complete states of a transaction the
// client submits. The raw transactions endpoint writes objects as given,
// without schema validation (gramps-web-api v3.26.1
// api/resources/transactions.py:84-95), so a malformed state would be stored.
func validateSubmittedTransaction(kind resource.Type, before, after resource.Object, i int) error {
	for _, state := range []resource.Object{before, after} {
		if state == nil {
			continue
		}
		if kind.HasIDs() && state.Str("gramps_id") == "" {
			return fmt.Errorf("transaction %d requires a native Gramps ID", i)
		}
		if err := resource.ValidateNativeState(kind, state); err != nil {
			return fmt.Errorf("transaction %d: %w", i, err)
		}
	}
	if before != nil && after != nil {
		for _, field := range slices.Sorted(maps.Keys(before)) {
			if _, found := after[field]; !found {
				return fmt.Errorf("transaction %d omitted native field %s from its new full state", i, field)
			}
		}
	}
	return nil
}

// TransactionTarget applies submitted native transactions in order to the
// tree-before snapshots, checking each transaction's states and old state, and
// returns the final snapshots by type/handle with a diff for every changed
// record.
func TransactionTarget(treeBefore []resource.RecordSnapshot, transactions []resource.Object) (map[string]resource.RecordSnapshot, []planmodel.RecordDiff, error) {
	initial := map[string]resource.RecordSnapshot{}
	for _, before := range treeBefore {
		initial[before.Type.Name+"/"+before.Record.Str("handle")] = before
	}
	final := maps.Clone(initial)
	for i, transaction := range transactions {
		kind, before, after, err := NativeTransaction(transaction, i)
		if err == nil {
			err = validateSubmittedTransaction(kind, before, after, i)
		}
		if err != nil {
			return nil, nil, err
		}
		key := kind.Name + "/" + transaction.Str("handle")
		current, present := final[key]
		if before == nil && present || before != nil && !present {
			return nil, nil, fmt.Errorf("transaction %d conflicts with existing/absent %s", i, key)
		}
		if before != nil {
			field, err := SnapshotDifference(before, current.Record, true)
			if err != nil {
				return nil, nil, err
			}
			if field != "" {
				return nil, nil, fmt.Errorf("transaction %d old state differs at %s; native conflict checks remain enabled", i, field)
			}
		}
		if after == nil {
			delete(final, key)
		} else {
			final[key] = resource.RecordSnapshot{Type: kind, Record: after}
		}
	}
	changes := []planmodel.RecordDiff{}
	keys := map[string]bool{}
	for key := range initial {
		keys[key] = true
	}
	for key := range final {
		keys[key] = true
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		before, after := initial[key], final[key]
		field, err := SnapshotDifference(before.Record, after.Record, true)
		if err != nil {
			return nil, nil, err
		}
		if field != "" {
			kind := before.Type
			if kind == (resource.Type{}) {
				kind = after.Type
			}
			changes = append(changes, Diff(kind, before.Record, after.Record))
		}
	}
	return final, changes, nil
}
