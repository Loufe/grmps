package cli

import (
	"slices"

	"github.com/spf13/cobra"
)

// attachHandleListFlags adds --add and --remove for the named handle lists.
func attachHandleListFlags(cmd *cobra.Command, lists []string, add, remove *[]string) {
	names, repeat := choiceList(lists), "(repeatable)"
	if slices.Contains(lists, "tag_list") {
		repeat = "(repeatable; tag_list also takes name:NAME)"
	}
	cmd.Flags().StringArrayVar(add, "add", nil, "Add LIST=ID|HANDLE, where LIST is "+names+" "+repeat)
	cmd.Flags().StringArrayVar(remove, "remove", nil, "Remove LIST=ID|HANDLE, where LIST is "+names+" (repeatable)")
}
