package output

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// Text output is for reading on a terminal. Paginated collections render as a
// table with a completeness line, server status groups component versions,
// and records render as aligned fields followed by one line per linked entry.
// Dates, gender codes and history transactions are decoded. Handles, handle
// lists, raw columns and other codes stay in JSON output, except a native
// record's single references, such as an event's place.

func writeText(writer io.Writer, data []byte, details bool) error {
	var value any
	if err := jsoninput.Decode(data, &value); err != nil {
		return fmt.Errorf("--format text requires JSON: %w", err)
	}
	var out strings.Builder
	switch value := textValues(value).(type) {
	case map[string]any:
		switch {
		case isCollection(value):
			renderCollection(&out, value, details)
		case isStatus(value):
			renderStatus(&out, value)
		default:
			renderObject(&out, value, 0)
		}
	case []any:
		renderList(&out, value, 0)
	default:
		out.WriteString(textScalar(value) + "\n")
	}
	_, err := io.WriteString(writer, out.String())
	return err
}

// textValues prepares decoded output for reading: history transactions take
// their text view and native gender codes their names.
func textValues(value any) any {
	switch value := value.(type) {
	case map[string]any:
		if isTransaction(value) {
			return transactionView(value)
		}
		for key, item := range value {
			value[key] = textValues(item)
			if code, ok := item.(json.Number); ok && key == "gender" {
				if index, err := code.Int64(); err == nil && index >= 0 && index < int64(len(schema.GenderNames)) {
					value[key] = schema.GenderNames[index]
				}
			}
		}
	case []any:
		for i, item := range value {
			value[i] = textValues(item)
		}
	}
	return value
}

// isCollection recognizes Collection envelopes and research view sections.
func isCollection(value map[string]any) bool {
	_, records := value["records"].([]any)
	_, count := value["count"]
	_, total := value["total"]
	_, complete := value["complete"]
	return records && count && total && complete
}

var collectionKeys = []string{"records", "count", "total", "complete", "page", "page_size", "next_page"}

func renderCollection(out *strings.Builder, value map[string]any, details bool) {
	if details {
		for _, item := range value["records"].([]any) {
			if record, ok := item.(map[string]any); ok {
				renderObject(out, record, 0)
			} else {
				renderList(out, []any{item}, 0)
			}
			out.WriteByte('\n')
		}
	} else {
		renderList(out, value["records"].([]any), 0)
	}
	count, total := textScalar(value["count"]), textScalar(value["total"])
	summary, noun := count, count
	if value["total"] != nil && total != count {
		summary, noun = count+" of "+total, total
	}
	if noun == "1" {
		summary += " record"
	} else {
		summary += " records"
	}
	if value["total"] == nil {
		summary += ", total unknown"
	}
	if page := value["page"]; page != nil {
		summary = "Page " + textScalar(page) + ": " + summary
	}
	if value["complete"] != true {
		summary += ", incomplete"
	}
	if next := value["next_page"]; next != nil {
		summary += "; next page " + textScalar(next)
	}
	out.WriteString(summary + "\n")
	rest := maps.Clone(value)
	for _, key := range collectionKeys {
		delete(rest, key)
	}
	if len(rest) > 0 {
		renderObject(out, rest, 0)
	}
}

func isStatus(value map[string]any) bool {
	_, ok := value["gramps_webapi"].(map[string]any)
	return ok
}

// renderStatus leads with component versions, such as Gramps and the Web
// API, followed by the remaining server metadata.
func renderStatus(out *strings.Builder, value map[string]any) {
	versions, rest := map[string]any{}, map[string]any{}
	for key, item := range value {
		component, _ := item.(map[string]any)
		version, ok := component["version"]
		if !ok {
			rest[key] = item
			continue
		}
		others := maps.Clone(component)
		delete(others, "version")
		text := textScalar(version)
		if details := describe(others); details != "" {
			text += " (" + details + ")"
		}
		versions[key] = text
	}
	renderObject(out, map[string]any{"versions": versions}, 0)
	renderObject(out, rest, 0)
}

// hiddenField reports native bookkeeping that text views leave to JSON:
// handles and handle lists, codes, and offline native columns. A ref is
// shown only as an offline collection reference (kind:ID); Gramps references
// hold handles.
func hiddenField(key string, value any) bool {
	switch key {
	case "handle", "raw", "section_status", "_class", "record_hash":
		return true
	case "ref":
		text, _ := value.(string)
		return !strings.Contains(text, ":")
	case "metadata", "attachment":
		return nativeColumns(value)
	}
	if list, ok := value.([]any); ok && strings.HasSuffix(key, "_list") && !slices.ContainsFunc(list, func(item any) bool { _, ok := item.(string); return !ok }) {
		return true
	}
	return strings.HasSuffix(key, "_handle") || strings.HasSuffix(key, "_handles") || strings.HasSuffix(key, "_code") || strings.HasSuffix(key, "_raw")
}

// nativeColumns recognizes offline link rows, keyed by native column names.
func nativeColumns(value any) bool {
	row, _ := value.(map[string]any)
	for key := range row {
		if key == "" || !unicode.IsUpper([]rune(key)[0]) {
			return false
		}
	}
	return len(row) > 0
}

func textLabel(key string) string {
	if key == "gramps_id" {
		return "ID"
	}
	if key == "sha256" {
		return "SHA256"
	}
	return strings.ReplaceAll(key, "_", " ")
}

func textScalar(value any) string {
	if value == nil {
		return "—"
	}
	text, ok := value.(string)
	if !ok {
		var err error
		if text, err = resource.EncodeText(value); err != nil {
			return "?"
		}
	}
	var out strings.Builder
	for _, r := range text {
		if unicode.IsControl(r) {
			fmt.Fprintf(&out, "\\u%04x", r)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit-1]) + "…"
}

func textKeys(object map[string]any) []string {
	preferred := []string{"gramps_id", "ref", "name", "title", "label", "type", "date", "birth", "death", "status", "priority", "author", "publication", "page", "source", "role", "relationship", "description", "desc", "text"}
	keys := []string{}
	for _, key := range preferred {
		if _, ok := object[key]; ok {
			keys = append(keys, key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(object)) {
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

func isScalar(value any) bool {
	switch value.(type) {
	case map[string]any, []any:
		return false
	}
	return true
}

func scalars(values []any) bool {
	return !slices.ContainsFunc(values, func(value any) bool { return !isScalar(value) })
}

func joinScalars(values []any) string {
	parts := make([]string, len(values))
	for i, value := range values {
		parts[i] = textScalar(value)
	}
	return strings.Join(parts, ", ")
}

// isDate recognizes native Gramps dates and offline collection dates, which
// keep their stored encoding beside decoded components.
func isDate(value map[string]any) bool {
	if resource.NativeDate(value) {
		return true
	}
	_, raw := value["raw"].(string)
	kind, _ := value["kind"].(string)
	return raw && collection.DateKind(kind).Known()
}

func dateText(value map[string]any) string {
	if resource.NativeDate(value) {
		return dates.DateText(value)
	}
	var date collection.Date
	body, err := json.Marshal(value)
	if err != nil || json.Unmarshal(body, &date) != nil {
		return textScalar(value["raw"])
	}
	return textScalar(date.Display())
}

// identified objects, records and references, render as one-line entries.
func identified(value map[string]any) bool {
	for _, key := range []string{"gramps_id", "ref", "name", "title", "label"} {
		if item, ok := value[key].(string); ok && item != "" && !hiddenField(key, item) {
			return true
		}
	}
	return false
}

// renderObject prints scalar and one-line fields aligned, then sections,
// lists and nested objects as indented blocks.
func renderObject(out *strings.Builder, object map[string]any, depth int) {
	indent := strings.Repeat("  ", depth)
	table := tabwriter.NewWriter(out, 0, 4, 1, ' ', 0)
	pair := func(key, value string) {
		// The table's strings.Builder cannot fail; writeText checks the final output.
		_, _ = fmt.Fprintf(table, "%s%s:\t%s\n", indent, textLabel(key), value)
	}
	var blocks []string
	for _, key := range textKeys(object) {
		value := object[key]
		if hiddenField(key, value) {
			continue
		}
		switch value := value.(type) {
		case nil:
		case string:
			if value != "" {
				pair(key, textScalar(value))
			}
		case []any:
			switch {
			case len(value) == 0:
				pair(key, "none")
			case scalars(value):
				pair(key, joinScalars(value))
			default:
				blocks = append(blocks, key)
			}
		case map[string]any:
			switch {
			case len(value) == 0, isCollection(value) && len(value["records"].([]any)) == 0 && value["complete"] == true:
				pair(key, "none")
			case isDate(value):
				if text := dateText(value); text != "" {
					pair(key, text)
				}
			case identified(value) && len(sublists(value)) == 0:
				pair(key, describe(value))
			default:
				blocks = append(blocks, key)
			}
		default:
			pair(key, textScalar(value))
		}
	}
	_ = table.Flush() // Writes to a strings.Builder cannot fail.
	for _, key := range blocks {
		switch value := object[key].(type) {
		case []any:
			fmt.Fprintf(out, "%s%s (%d):\n", indent, textLabel(key), len(value))
			renderList(out, value, depth+1)
		case map[string]any:
			switch {
			case isCollection(value):
				fmt.Fprintf(out, "%s%s (%s):\n", indent, textLabel(key), sectionCount(value))
				renderList(out, value["records"].([]any), depth+1)
			case identified(value):
				fmt.Fprintf(out, "%s%s:\n", indent, textLabel(key))
				renderEntry(out, value, depth+1)
			default:
				fmt.Fprintf(out, "%s%s:\n", indent, textLabel(key))
				renderObject(out, value, depth+1)
			}
		}
	}
}

func sectionCount(section map[string]any) string {
	count := textScalar(section["count"])
	if total := section["total"]; total != nil && textScalar(total) != count {
		count += " of " + textScalar(total)
	}
	if section["complete"] != true {
		count += ", incomplete"
	}
	return count
}

// renderList prints flat rows as a table and other entries one per line.
func renderList(out *strings.Builder, items []any, depth int) {
	indent := strings.Repeat("  ", depth)
	if len(items) == 0 {
		fmt.Fprintf(out, "%snone\n", indent)
		return
	}
	items = slices.Clone(items)
	rows := make([]map[string]any, 0, len(items))
	flat := true
	for i, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			rows = nil
			break
		}
		row = lifted(row)
		items[i], rows = row, append(rows, row)
		for key, cell := range row {
			if !hiddenField(key, cell) && !flatCell(cell) {
				flat = false
			}
		}
	}
	switch {
	case rows != nil && flat:
		renderTable(out, rows, indent)
	default:
		for _, item := range items {
			if entry, ok := item.(map[string]any); ok {
				renderEntry(out, entry, depth)
			} else {
				fmt.Fprintf(out, "%s%s\n", indent, textScalar(item))
			}
		}
	}
}

func flatCell(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		return isDate(value)
	case []any:
		return scalars(value)
	}
	return true
}

func renderTable(out *strings.Builder, rows []map[string]any, indent string) {
	columns := map[string]any{}
	for _, row := range rows {
		for key, cell := range row {
			if !hiddenField(key, cell) && cellText(cell) != "" {
				columns[key] = nil
			}
		}
	}
	keys := textKeys(columns)
	var lines strings.Builder
	table := tabwriter.NewWriter(&lines, 0, 4, 2, ' ', 0)
	headers := make([]string, len(keys))
	for i, key := range keys {
		headers[i] = textLabel(key)
	}
	// The table buffers in strings.Builder; writeText checks the final output.
	_, _ = fmt.Fprintln(table, indent+strings.Join(headers, "\t"))
	for _, row := range rows {
		cells := make([]string, len(keys))
		for i, key := range keys {
			cells[i] = shorten(cellText(row[key]), 80)
		}
		_, _ = fmt.Fprintln(table, indent+strings.Join(cells, "\t"))
	}
	_ = table.Flush() // Writes to a strings.Builder cannot fail.
	for line := range strings.Lines(lines.String()) {
		out.WriteString(strings.TrimRight(line, " \n") + "\n")
	}
}

func cellText(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case map[string]any:
		return dateText(value)
	case []any:
		return joinScalars(value)
	}
	return textScalar(value)
}

// renderEntry prints an entry headline and its linked lists. Leaf lists stay
// inline; nested lists retain their hierarchy and section counts.
func renderEntry(out *strings.Builder, entry map[string]any, depth int) {
	indent := strings.Repeat("  ", depth)
	line := describe(entry)
	if line == "" {
		line = "(no details)"
	}
	fmt.Fprintf(out, "%s%s\n", indent, line)
	for _, list := range sublists(entry) {
		label := textLabel(list.key)
		if list.section != nil {
			label += " (" + sectionCount(list.section) + ")"
		}
		nested := slices.ContainsFunc(list.items, func(item any) bool {
			object, ok := item.(map[string]any)
			return ok && len(sublists(object)) > 0
		})
		if nested {
			fmt.Fprintf(out, "%s  %s:\n", indent, label)
			renderList(out, list.items, depth+2)
			continue
		}
		parts := make([]string, len(list.items))
		for i, item := range list.items {
			if object, ok := item.(map[string]any); ok {
				parts[i] = describe(object)
			} else {
				parts[i] = textScalar(item)
			}
		}
		text := strings.Join(parts, "; ")
		if len(parts) == 0 {
			text = "none"
		}
		fmt.Fprintf(out, "%s  %s: %s\n", indent, label, text)
	}
}

type sublist struct {
	key     string
	items   []any
	section map[string]any
}

// sublists returns object lists and incomplete sections held by an entry or
// the record it wraps, preserving envelopes for their counts.
func sublists(entry map[string]any) []sublist {
	var lists []sublist
	for _, key := range textKeys(entry) {
		value := entry[key]
		if hiddenField(key, value) {
			continue
		}
		switch value := value.(type) {
		case []any:
			if !scalars(value) {
				lists = append(lists, sublist{key: key, items: value})
			}
		case map[string]any:
			if isCollection(value) {
				if records := value["records"].([]any); len(records) > 0 || value["complete"] != true {
					lists = append(lists, sublist{key: key, items: records, section: value})
				}
			} else if wrapperKeys[key] {
				lists = append(lists, sublists(value)...)
			}
		}
	}
	return lists
}

// wrapperKeys hold the record an entry is about; its headline leads the
// entry's line.
var wrapperKeys = map[string]bool{"person": true, "family": true, "event": true, "place": true, "source": true, "citation": true, "repository": true, "media": true, "note": true, "record": true, "owner": true, "file": true}

// valueKeys hold the value an entry is, such as a native attribute beside its
// evidence; its fields print as the entry's own, so a list of them stays a
// table.
var valueKeys = []string{"attribute"}

// lifted returns entry with the fields of the object under a value key in its
// place.
func lifted(entry map[string]any) map[string]any {
	for _, key := range valueKeys {
		if value, ok := entry[key].(map[string]any); ok {
			out := maps.Clone(value)
			for name, field := range entry {
				if name != key {
					out[name] = field
				}
			}
			return out
		}
	}
	return entry
}

// primaryKeys describe an entry without a label.
var primaryKeys = map[string]bool{"name": true, "title": true, "label": true, "type": true, "relationship": true, "date": true, "page": true, "description": true, "desc": true, "text": true}

// describe summarizes an object on one line: its headline, then its other
// fields in parentheses.
func describe(object map[string]any) string {
	headline, fields := describeParts(object)
	extras := make([]string, len(fields))
	for i, field := range fields {
		extras[i] = field.label + " " + field.value
	}
	switch {
	case len(extras) == 0:
		return headline
	case headline == "":
		return strings.Join(extras, ", ")
	}
	return headline + " (" + strings.Join(extras, ", ") + ")"
}

type field struct{ label, value string }

// describeParts returns an object's headline (identifier, principal values
// and the records it wraps) and its labeled other fields. Native reference
// fields join the entry's fields unless they repeat a value already shown.
func describeParts(object map[string]any) (string, []field) {
	object = lifted(object)
	if isDate(object) {
		return dateText(object), nil
	}
	var main []string
	var fields []field
	for _, key := range textKeys(object) {
		value := object[key]
		if key == "gramps_id" || key == "ref" || key == "kind" && isRefKind(object, value) || hiddenField(key, value) {
			continue
		}
		var text string
		switch value := value.(type) {
		case nil:
			continue
		case []any:
			if len(value) == 0 || !scalars(value) {
				continue
			}
			text = joinScalars(value)
		case map[string]any:
			if isCollection(value) {
				continue
			}
			switch {
			case wrapperKeys[key]:
				headline, _ := describeParts(value)
				main = addHeadline(main, headline)
				continue
			case key == "reference" || key == "metadata":
				_, more := describeParts(value)
				for _, extra := range more {
					if !slices.ContainsFunc(fields, func(f field) bool { return f.value == extra.value }) {
						fields = append(fields, extra)
					}
				}
				continue
			}
			text = describe(value)
		default:
			text = shorten(textScalar(value), 80)
		}
		switch {
		case text == "":
		case primaryKeys[key]:
			main = append(main, text)
		default:
			fields = append(fields, field{textLabel(key), text})
		}
	}
	headline := strings.Join(main, ", ")
	if id := recordID(object); id != "" {
		headline = strings.TrimSpace(id + " " + headline)
	}
	return headline, fields
}

// addHeadline adds a wrapped record's headline, keeping the fuller of two
// headlines for the same record.
func addHeadline(main []string, headline string) []string {
	if headline == "" {
		return main
	}
	for i, existing := range main {
		if headline == existing || strings.HasPrefix(existing, headline+" ") {
			return main
		}
		if strings.HasPrefix(headline, existing+" ") {
			main[i] = headline
			return main
		}
	}
	return append(main, headline)
}

// isRefKind reports a kind already shown by a collection reference's prefix.
func isRefKind(object map[string]any, kind any) bool {
	text, _ := kind.(string)
	return text != "" && strings.HasPrefix(recordID(object), text+":")
}

func recordID(object map[string]any) string {
	if id, ok := object["gramps_id"].(string); ok && id != "" {
		return id
	}
	if ref, ok := object["ref"].(string); ok && !hiddenField("ref", ref) {
		return ref
	}
	return ""
}
