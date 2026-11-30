package resource

import (
	"context"
	"errors"
	"github.com/Loufe/grmps/internal/output"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

func HandleValues(record Object, key string) []string {
	out := []string{}
	items, _ := record[key].([]any)
	for _, item := range items {
		if handle, ok := item.(string); ok && handle != "" && !slices.Contains(out, handle) {
			out = append(out, handle)
		}
	}
	return out
}
func ReferenceHandles(record Object, key string) []string {
	handles := []string{}
	for _, ref := range List(record[key]) {
		if handle := ref.Str("ref"); handle != "" && !slices.Contains(handles, handle) {
			handles = append(handles, handle)
		}
	}
	return handles
}

// NameText renders the stored parts of a native person name.
func NameText(name Object) string {
	parts := []string{}
	for _, key := range []string{"title", "first_name"} {
		if s := name.Str(key); s != "" {
			parts = append(parts, s)
		}
	}
	for _, surname := range List(name["surname_list"]) {
		s := strings.TrimSpace(surname.Str("prefix") + " " + surname.Str("surname"))
		if s != "" {
			parts = append(parts, s)
		}
	}
	if suffix := name.Str("suffix"); suffix != "" {
		parts = append(parts, suffix)
	}
	return strings.Join(parts, " ")
}

func GenderCode(name string) (int, error) {
	if code := slices.Index(output.GenderNames, strings.ToLower(strings.TrimSpace(name))); code >= 0 {
		return code, nil
	}
	return 0, fault.InvalidInput(errors.New("gender must be female, male, unknown or other"))
}

// GenderName returns "" for an unrecognized native code.
func GenderName(code string) string {
	return output.Gender(code)
}

func PersonSummary(person Object) Object {
	return Object{"handle": person["handle"], "gramps_id": person["gramps_id"], "name": NameText(person.Obj("primary_name")), "gender": GenderName(person.Str("gender"))}
}

// CopyRecords batch-reads distinct handles in order and returns private copies.
func (l *Lookup) CopyRecords(ctx context.Context, kind Type, handles []string) ([]Object, error) {
	records, err := l.BorrowRecords(ctx, kind, handles)
	if err != nil {
		return nil, err
	}
	for i, record := range records {
		if records[i], err = Clone(record); err != nil {
			return nil, err
		}
	}
	return records, nil
}

// BorrowRecords batch-reads distinct handles in order for read-only traversal;
// the records belong to the lookup and must not be modified.
func (l *Lookup) BorrowRecords(ctx context.Context, kind Type, handles []string) ([]Object, error) {
	if err := l.Batch(ctx, kind, handles); err != nil {
		return nil, err
	}
	records := []Object{}
	seen := map[string]bool{}
	for _, handle := range handles {
		if handle == "" || seen[handle] {
			continue
		}
		seen[handle] = true
		record, err := l.BorrowByHandle(ctx, kind, handle)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

// PlaceName prefers the stored title, then the native place name.
func PlaceName(place Object) string {
	if title := place.Str("title"); title != "" {
		return title
	}
	return place.Obj("name").Str("value")
}

// SummarizeSearch reports a search result's identity and matching record type.
func SummarizeSearch(result Object) Object {
	kind := result.Str("object_type")
	item := Object{"handle": result["handle"]}
	if t, ok := Find(kind); ok && result.Obj("object") != nil {
		item = t.Summary().Of(result.Obj("object"))
	}
	item["type"] = kind
	return item
}
