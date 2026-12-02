package cli

import (
	"fmt"
	"io"
	"strconv"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (r nameFormatCatalog) WriteText(w io.Writer) error {
	p := output.NewText(w)
	resource.CompleteListing(r.Formats).RenderText(p, "Name formats", "", []string{"Number", "Name", "Active", "Template", "Origin"}, func(format resource.Object) []string {
		return []string{format.Str("number"), format.Str("name"), fmt.Sprint(format["active"]), format.Str("format"), format.Str("origin")}
	})
	return p.Err()
}

func (r selectedNameFormat) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.Str("number"), r.Str("name"))
	p.Fields(output.Field("Active", r.Object["active"]), output.Field("Format", r.Object["format"]), output.Field("Origin", r.Object["origin"]))
	return p.Err()
}

func (r nameGroupCatalog) WriteText(w io.Writer) error {
	p := output.NewText(w)
	resource.CompleteListing(r.Mappings).RenderText(p, "Surname groups", "", []string{"Surname", "Group"}, func(mapping resource.Object) []string {
		return []string{mapping.Str("surname"), mapping.Str("group")}
	})
	return p.Err()
}

func (r personNames) WriteText(w io.Writer) error {
	p := output.NewText(w)
	primary, _ := r.PrimaryName.(map[string]any)
	p.Line(nativecode.TypeName(r.GrampsID), resource.NameText(primary))
	alternate := resource.List(r.AlternateNames)
	rows := make([][]string, 0, len(alternate)+1)
	if primary != nil {
		rows = append(rows, personNameRow("primary", primary))
	}
	for i, name := range alternate {
		rows = append(rows, personNameRow(strconv.Itoa(i), name))
	}
	p.Section("Names", len(rows), func(p *output.Layout) {
		p.Table([]string{"Selector", "Name", "Type", "Nickname", "Display format", "Surname group"}, rows)
	})
	return p.Err()
}

func personNameRow(selector string, name resource.Object) []string {
	format := name.Str("display_as")
	if format == "0" {
		format = "0 (default)"
	}
	return []string{selector, resource.NameText(name), nativecode.TypeName(name["type"]), name.Str("nick"), format, name.Str("group_as")}
}
