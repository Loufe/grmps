package planmodel

import (
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

// RenderText shows the full plan --result record selects as data.
func (plan Reconciliation) RenderText(p *output.Layout) { output.WriteData(p, plan) }

func (o Outcome) RenderText(p *output.Layout) {
	o.RenderDiff(p, nil)
}

// RenderDiff leads with the outcome and affected records, followed by any
// field changes and recovery instructions.
func (o Outcome) RenderDiff(p *output.Layout, diff []RecordDiff) {
	p.Fields(output.Field("outcome", o.Outcome), output.Field("verified", o.Verified))
	if len(o.Affected) > 0 {
		p.Section("Affected records", len(o.Affected), func(p *output.Layout) {
			for _, record := range o.Affected {
				ref := resource.RecordRef{Type: record.Type, GrampsID: record.GrampsID}
				p.Line(ref.TextLabel(), string(record.Outcome), changedFields(ref, record.Changed))
			}
		})
	}
	if len(diff) > 0 {
		p.Section("Record changes", len(diff), func(p *output.Layout) {
			for _, record := range diff {
				p.Document(record)
			}
		})
	}
	if len(o.Recovery) > 0 {
		p.Section("Recovery", len(o.Recovery), func(p *output.Layout) {
			for _, step := range o.Recovery {
				p.Line(step)
			}
		})
	}
}

func changedFields(ref resource.RecordRef, fields []string) string {
	names := make([]string, 0, len(fields))
	for _, field := range fields {
		if fieldName := readableField(ref, field); fieldName != "" {
			names = append(names, fieldName)
		}
	}
	if len(names) > 0 {
		return "(" + strings.Join(names, ", ") + ")"
	}
	return ""
}

// readableField labels a changed field, leaving out native identifiers and
// bookkeeping other than lists.
func readableField(ref resource.RecordRef, path string) string {
	for part := range strings.SplitSeq(path, ".") {
		if !strings.HasSuffix(part, "_list") && !output.NativeFieldVisible(part) {
			return ""
		}
	}
	return ref.FieldLabels(path)
}

func (r RecordDiff) RenderText(p *output.Layout) {
	status := ""
	if r.Uncertain {
		status = "(unverified)"
	}
	p.Line(r.TextLabel(), r.Action, status)
	p.Indent(r.RenderChanges)
}

// RenderChanges lists the changed fields, labelled for r's record type,
// without the record line RenderText leads with.
func (r RecordDiff) RenderChanges(p *output.Layout) {
	fields := make([]output.Pair, 0, len(r.Changes))
	for _, change := range r.Changes {
		path := change.Str("field")
		if name := readableField(r.RecordRef, path); name != "" {
			fields = append(fields, output.Field(name, recordChangeText(change, path)))
		}
	}
	p.Fields(fields...)
}

func recordChangeText(change resource.Object, path string) string {
	before, after := changeText(change, "from", path), changeText(change, "to", path)
	if before == after {
		return "changed (" + before + ")"
	}
	return before + " → " + after
}

func changeText(change resource.Object, side, path string) string {
	value, found := change[side]
	if !found {
		return "(absent)"
	}
	if value == nil {
		return "(null)"
	}
	field := path[strings.LastIndex(path, ".")+1:]
	switch value := value.(type) {
	case []any:
		if len(value) == 1 {
			return "1 entry"
		}
		return fmt.Sprintf("%d entries", len(value))
	case map[string]any:
		if date := output.Date(value); date != "" && value["dateval"] != nil {
			return date
		}
		return "(record details)"
	default:
		if value == "" {
			return `""`
		}
		if _, ref := resource.ReferenceField(path); ref || strings.HasSuffix(field, "_index") {
			return "linked record"
		}
		return output.ServerValue(field, value)
	}
}
