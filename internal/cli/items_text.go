package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (r itemListing) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.TextLabel())
	list := r.List[strings.LastIndexByte(r.List, '.')+1:]
	r.RenderText(p, output.ServerLabel(r.List), "", []string{"Item", "Type", "Date", "Selector", "Unique"}, func(item itemRow) []string {
		label, kind := itemText(list, item.Record)
		return []string{label, kind, output.Date(item.Record.Obj("date")), item.Selector, fmt.Sprint(item.Unique)}
	})
	return p.Err()
}

func itemText(list string, item resource.Object) (label, kind string) {
	kind = nativecode.TypeName(item["type"])
	switch list {
	case "alternate_names":
		return resource.NameText(item), kind
	case "surname_list":
		return itemFields(item, " ", "prefix", "surname"), nativecode.TypeName(item["origintype"])
	case "urls":
		return itemFields(item, " — ", "path", "desc"), kind
	case "address_list", "alt_loc":
		return resource.AddressLabel(item), kind
	case "reporef_list":
		return item.Str("call_number"), nativecode.TypeName(item["media_type"])
	default:
		return item.Str("value"), kind
	}
}

func itemFields(item resource.Object, sep string, keys ...string) string {
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		if value := item.Str(key); value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, sep)
}
