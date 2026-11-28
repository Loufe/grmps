package cli

import (
	"github.com/spf13/cobra"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// attachGenericEditFlags adds the patch flags and the list and attribute
// flags kind's records can use.
func attachGenericEditFlags(cmd *cobra.Command, kind resource.Type, options *write.MutationInput, input *string) {
	inputFlag(cmd, input, "input", "JSON object merged field by field into the record (arrays replace), @FILE or @-; applied before typed flags")
	cmd.Flags().StringArrayVar(&options.Sets, "set", nil, "Set PATH=VALUE, where PATH is dot-separated object fields (repeatable; last wins)")
	fields := resource.EditableFields(kind)
	if len(fields.HandleLists) > 0 {
		attachHandleListFlags(cmd, fields.HandleLists, &options.Adds, &options.Removes)
	}
	if len(fields.LinkLists) > 0 {
		attachLinkFlags(cmd, fields.LinkLists, &options.LinkAdds, &options.LinkRemoves, &options.LinkReplaces)
	}
	if fields.Attributes {
		attachAttributeFlags(cmd, &options.Attributes)
	}
}

var friendlyFields = map[resource.Type]map[string]string{
	resource.Sources:      {"title": "title", "author": "author", "publication": "pubinfo", "abbreviation": "abbrev"},
	resource.Repositories: {"name": "name", "type": "type"},
	resource.Places:       {"name": "name.value", "language": "name.lang", "name-date": "name.date", "code": "code", "title": "title", "type": "place_type", "latitude": "lat", "longitude": "long"},
	resource.Citations:    {"page": "page", "confidence": "confidence", "date": "date"},
	resource.Tags:         {"name": "name", "color": "color", "priority": "priority"},
	resource.Media:        {"description": "desc"},
}

func attachAttributeFlags(cmd *cobra.Command, edits *resource.AttributeEdits) {
	cmd.Flags().StringArrayVar(&edits.Set, "attribute", nil, "Set attribute TYPE to VALUE as TYPE=VALUE, keeping its citations and notes (repeatable)")
	cmd.Flags().StringArrayVar(&edits.Remove, "remove-attribute", nil, "Remove the attribute of this TYPE if present; refused when several share the type (repeatable)")
}
