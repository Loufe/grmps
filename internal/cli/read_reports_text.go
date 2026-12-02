package cli

import (
	"fmt"
	"maps"
	"slices"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (r calendarTokenStatus) RenderText(p *output.Layout) {
	p.Fields(output.Field("Scope", r.Scope), output.Field("Active", r.Active))
}

func (r exporterOptions) RenderText(p *output.Layout) {
	p.Line(r.Exporter.Str("name"), r.Exporter.Str("description"))
	p.Fields(output.Field("API version", r.OptionSchemaAPIVersion))
	list := resource.CompleteListing(r.Options)
	list.Table(p, "Options", "", []string{"Option", "Type", "Description"}, func(option resource.Object) []string {
		return []string{option.Str("name"), option.Str("type"), option.Str("description")}
	})
}

func (r adminCapabilities) RenderText(p *output.Layout) {
	p.Line(r.Username)
	p.Fields(output.Field("Role", r.Role), output.Field("Tree", r.Tree), output.Field("API version", r.APISchemaVersion))
	p.Lines("Permissions", r.Permissions)
	p.Section("Operations", len(r.Operations), func(p *output.Layout) {
		rows := make([][]string, 0, len(r.Operations))
		for _, name := range slices.Sorted(maps.Keys(r.Operations)) {
			rows = append(rows, []string{output.ServerLabel(name), fmt.Sprint(r.Operations[name])})
		}
		p.Table([]string{"Operation", "Allowed"}, rows)
	})
	p.Lines("Server settings", r.ServerConfigurationKeys)
}
