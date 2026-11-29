package schema

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
)

func (r WritableFields) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Record type", r.Type), output.Field("Gramps Web API", r.APIVersion), output.Field("Path", r.Path), output.Field("Depth", r.Depth))
	p.Section("Fields", len(r.Fields), func(p *output.Layout) {
		for _, field := range r.Fields {
			field.renderText(p)
		}
	})
	return p.Err()
}

func (f FieldSchema) renderText(p *output.Layout) {
	typ := f.Type
	if f.ItemsType != "" {
		typ += " of " + f.ItemsType
	}
	p.Line(f.Path, "("+typ+")")
	p.Indent(func(p *output.Layout) {
		f.renderInput(p)
		if len(f.ReadableValues) > 0 {
			rows := make([][]string, 0, len(f.ReadableValues))
			for _, name := range slices.Sorted(maps.Keys(f.ReadableValues)) {
				rows = append(rows, []string{name, f.ReadableValues[name].String()})
			}
			p.Table([]string{"Value", "Code"}, rows)
		}
		p.Fields(output.Field("Examples", strings.Join(f.ReadableExamples, ", ")),
			output.Field("Calendars", strings.Join(f.Calendars, ", ")), output.Field("New years", strings.Join(f.NewYears, ", ")))
	})
}

func (f FieldSchema) renderInput(p *output.Layout) {
	p.Fields(output.Field("Workflow", f.Workflow), output.Field("Edit with", f.EditWith),
		output.Field("Writable", f.Writable), output.Field("Nullable", f.Nullable), output.Field("Required in full object", f.RequiredInFullObject),
		output.Field("Minimum", f.Minimum), output.Field("Maximum", f.Maximum))
	if f.InputOnly {
		p.Fields(output.Field("Input only", true))
	}
	if f.Constant != nil {
		p.Fields(output.Field("Constant", *f.Constant))
	}
	if f.FieldExample != nil {
		p.Fields(output.Field("Example", encodeExample(f.Example)))
	}
	if len(f.Enum) > 0 {
		values := make([]string, len(f.Enum))
		for i, value := range f.Enum {
			values[i] = encodeExample(value)
		}
		p.Fields(output.Field("Allowed values", strings.Join(values, ", ")))
	}
}

func encodeExample(value any) string {
	data, err := jsoninput.Encode(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return strings.TrimSuffix(string(data), "\n")
}

func (r QuerySchema) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Resource", r.Resource), output.Field("Native type", r.NativeType), output.Field("Gramps Web API", r.APIVersion),
		output.Field("Gramps", r.GrampsVersion), output.Field("Query model", r.ModelVersion))
	queryEntries(p, "Columns", []string{"Name", "Type"}, []string{"name", "type"}, r.Columns)
	queryEntries(p, "Relationships", []string{"Name", "Target"}, []string{"name", "target"}, r.Relationships)
	queryEntries(p, "Collections", []string{"Name", "Select", "Target", "Condition scope"}, []string{"name", "select", "target", "condition_scope"}, r.Collections)
	return p.Err()
}

func queryEntries(p *output.Layout, section string, headers, keys []string, entries []map[string]any) {
	p.Section(section, len(entries), func(p *output.Layout) {
		rows := make([][]string, len(entries))
		for i, entry := range entries {
			row := make([]string, len(keys))
			for j, key := range keys {
				row[j], _ = entry[key].(string)
			}
			rows[i] = row
		}
		p.Table(headers, rows)
	})
}
