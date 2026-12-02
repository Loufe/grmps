package output

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/nativecode"
)

// WriteServer prints native objects and arrays whose fields are chosen by the server.
func WriteServer(w io.Writer, value any) error {
	p := NewText(w)
	renderServer(p, value)
	return p.Err()
}

func renderServer(p *Layout, value any) {
	switch value := value.(type) {
	case map[string]any:
		renderRecord(p, value)
	case []any:
		for _, item := range value {
			renderServer(p, item)
		}
	default:
		if text := textScalar(value); text != "" {
			p.Block(text)
		} else {
			p.Line()
		}
	}
}

func renderRecord(p *Layout, record map[string]any) {
	var fields []Pair
	var blocks []string
	for _, key := range serverKeys(record) {
		value := record[key]
		if !NativeFieldVisible(key) || value == nil || handleList(key, value) {
			continue
		}
		switch value := value.(type) {
		case []any:
			blocks = append(blocks, key)
		case map[string]any:
			if cell, ok := nativeObjectCell(key, value); ok {
				fields = append(fields, Field(ServerLabel(key), cell))
			} else {
				blocks = append(blocks, key)
			}
		default:
			fields = append(fields, Field(ServerLabel(key), ServerValue(key, value)))
		}
	}
	p.Fields(fields...)
	for _, key := range blocks {
		label, value := ServerLabel(key), record[key]
		if items, ok := value.([]any); ok {
			p.Section(label, len(items), func(p *Layout) { renderServer(p, items) })
		} else {
			p.Line(label + ":")
			p.Indent(func(p *Layout) { renderServer(p, value) })
		}
	}
}

func serverKeys(record map[string]any) []string {
	keys := make([]string, 0, len(record))
	preferred := [...]string{"gramps_id", "name", "title", "type", "date"}
	for _, key := range preferred {
		if _, ok := record[key]; ok {
			keys = append(keys, key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(record)) {
		if !slices.Contains(preferred[:], key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// NativeFieldVisible identifies native identifiers and bookkeeping fields that
// have no readable value outside the stored record.
func NativeFieldVisible(key string) bool {
	switch key {
	case "_class", "handle", "ref", "change", "record_hash":
		return false
	}
	return !strings.HasSuffix(key, "_handle") && !strings.HasSuffix(key, "_handles") &&
		!strings.HasSuffix(key, "_code") && !strings.HasSuffix(key, "_raw")
}

func handleList(key string, value any) bool {
	items, ok := value.([]any)
	return ok && strings.HasSuffix(key, "_list") && !slices.ContainsFunc(items, func(item any) bool {
		_, text := item.(string)
		return !text
	})
}

func ServerLabel(key string) string {
	switch key {
	case "gramps_id":
		return "ID"
	case "sha256":
		return "SHA256"
	}
	return strings.ReplaceAll(key, "_", " ")
}

// ServerValue decodes native scalar values and dates for display.
func ServerValue(key string, value any) string {
	switch {
	case key == "gender":
		if _, ok := value.(json.Number); ok {
			return nativecode.Gender(fmt.Sprint(value))
		}
	case dates.IsNative(value):
		return Date(value.(map[string]any))
	}
	return textScalar(value)
}

func textScalar(value any) string {
	switch value := value.(type) {
	case nil:
		return "—"
	case string:
		return value
	case json.Number:
		return value.String()
	case bool:
		return strconv.FormatBool(value)
	default:
		body, err := jsoninput.Encode(value)
		if err != nil {
			return "?"
		}
		return strings.TrimSuffix(string(body), "\n")
	}
}

// ServerTable prints the scalar fields of server-selected rows.
func ServerTable(p *Layout, records []map[string]any) {
	columns := map[string]any{}
	for _, record := range records {
		for key, value := range record {
			if NativeFieldVisible(key) && tableCell(key, value) != "" {
				columns[key] = nil
			}
		}
	}
	keys := serverKeys(columns)
	if len(keys) == 0 {
		return
	}
	headers := make([]string, len(keys))
	for i, key := range keys {
		headers[i] = ServerLabel(key)
	}
	rows := make([][]string, len(records))
	for i, record := range records {
		rows[i] = make([]string, len(keys))
		for j, key := range keys {
			rows[i][j] = tableCell(key, record[key])
		}
	}
	p.Table(headers, rows)
}

func tableCell(key string, value any) string {
	switch value := value.(type) {
	case nil, []any:
		return ""
	case map[string]any:
		text, _ := nativeObjectCell(key, value)
		return text
	}
	return ServerValue(key, value)
}

func nativeObjectCell(key string, value map[string]any) (string, bool) {
	switch {
	case key == "backlinks":
		return backlinkCounts(value), true
	case dates.IsNative(value):
		return Date(value), true
	default:
		return "", false
	}
}

// Native backlinks group linked record handles by type. Show counts because
// the response carries no Gramps IDs for those handles.
func backlinkCounts(links map[string]any) string {
	counts := make([]string, 0, len(links))
	for _, kind := range slices.Sorted(maps.Keys(links)) {
		if handles, ok := links[kind].([]any); ok && len(handles) > 0 {
			counts = append(counts, fmt.Sprintf("%s (%d)", kind, len(handles)))
		}
	}
	return strings.Join(counts, ", ")
}
