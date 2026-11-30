package audit

import (
	"context"

	"github.com/Loufe/grmps/internal/resource"
)

// DuplicateKeys reads the sources and notes compared by kind's duplicate rule
// and returns each record's current identity, in order. An empty key marks a
// record the audit would not group.
func DuplicateKeys(ctx context.Context, lookup *resource.Lookup, kind resource.Type, records []resource.Object) ([]string, error) {
	d := newAuditData()
	sources, notes := []string{}, []string{}
	for _, record := range records {
		d.add(kind, record, true)
		if kind == resource.Citations {
			sources = append(sources, record.Str("source_handle"))
		}
		if kind == resource.Citations || kind == resource.Sources {
			notes = append(notes, resource.HandleValues(record, "note_list")...)
		}
	}
	if err := d.readContext(ctx, lookup, resource.Sources, sources); err != nil {
		return nil, err
	}
	if err := d.readContext(ctx, lookup, resource.Notes, notes); err != nil {
		return nil, err
	}
	keys := make([]string, len(records))
	for i, record := range records {
		key, err := d.duplicateIdentity(resource.RecordSnapshot{Type: kind, Record: record})
		if err != nil {
			return nil, err
		}
		keys[i] = key
	}
	return keys, nil
}
