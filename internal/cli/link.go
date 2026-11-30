package cli

import (
	"strings"

	"github.com/spf13/cobra"
)

// attachLinkFlags adds --link-add, --link-remove and --link-replace for the
// named reference lists.
func attachLinkFlags(cmd *cobra.Command, lists []string, add, remove, replace *[]string) {
	required := []string{}
	for _, list := range lists {
		if field := map[string]string{"event_ref_list": "role", "person_ref_list": "rel"}[list]; field != "" {
			required = append(required, list+" needs "+field)
		}
	}
	usage := "Add LIST=JSON reference, where LIST is " + choiceList(lists) + " (repeatable"
	if len(required) > 0 {
		usage += "; " + strings.Join(required, ", ")
	}
	cmd.Flags().StringArrayVar(add, "link-add", nil, usage+")")
	cmd.Flags().StringArrayVar(remove, "link-remove", nil, "Remove the LIST=JSON reference matching its ref and any other given fields (repeatable)")
	cmd.Flags().StringArrayVar(replace, "link-replace", nil, `Change one reference: LIST={"match":{...},"value":{...}} (repeatable)`)
}
