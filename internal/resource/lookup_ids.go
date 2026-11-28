package resource

import (
	"context"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
)

func (l *Lookup) resolveIDBatch(ctx context.Context, kind Type, refs, ids, handles []string) error {
	resolved := map[string]string{}
	for chunk := range slices.Chunk(ids, 64) {
		query := StructuredQuery{Select: []any{"handle", "gramps_id"}, Where: []Object{{"column": "gramps_id", "op": "in", "value": StringArray(chunk)}}, Limit: 1000, Count: false}
		result, err := QueryRecords(ctx, l.client, kind, query, true, 0)
		if err != nil {
			return err
		}
		if !result.Complete {
			return fmt.Errorf("incomplete %s ID query", kind.Singular)
		}
		for _, row := range result.Items {
			id, idOK := row["gramps_id"].(string)
			handle, handleOK := row["handle"].(string)
			if !idOK || !handleOK || !slices.Contains(chunk, id) {
				return fmt.Errorf("ID query returned a malformed or unrequested %s identity", kind.Singular)
			}
			if _, err := requestedHandles([]string{handle}); err != nil {
				return err
			}
			if _, found := resolved[id]; found {
				return fault.Ambiguous(fmt.Errorf("multiple %s records with Gramps ID %q", kind.Singular, id))
			}
			resolved[id] = handle
			handles = append(handles, handle)
		}
	}
	if err := l.Batch(ctx, kind, handles); err != nil {
		return err
	}
	for _, ref := range refs {
		key, err := referenceKey(kind, ref)
		if err != nil {
			return err
		}
		if handle, found := resolved[key.value]; found && (key.mode == referenceID || key.mode == referenceAutomatic) {
			record := l.found[lookupKey{kind, referenceHandle, handle}]
			if record.Str("gramps_id") != key.value {
				return fault.Conflict(fmt.Errorf("%s Gramps ID %q changed during resolution; repeat the read", kind.Singular, key.value))
			}
			l.store(key, record)
		} else if l.cached(key) == nil && slices.Contains(ids, key.value) {
			if key.mode == referenceID {
				return fmt.Errorf("no %s with Gramps ID %q: %w", kind.Singular, key.value, errMissingID)
			}
			if key.mode == referenceAutomatic {
				record, err := l.ByHandle(ctx, kind, key.value)
				if err != nil {
					return fmt.Errorf("no %s with Gramps ID or handle %q: %w", kind.Singular, key.value, err)
				}
				l.store(key, l.found[lookupKey{kind, referenceHandle, record.Str("handle")}])
			}
		}
		if _, err := l.Find(ctx, kind, ref); err != nil {
			return err
		}
	}
	return nil
}
