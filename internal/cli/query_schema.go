package cli

import (
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/spf13/cobra"
)

const querySchemaHelp = "Works without a login. Columns are query names, which can differ from the stored JSON fields that schema lists. A relationship such as birth.place.title follows one link; collections such as events support count(NAME) and exists conditions."

const querySchemaExample = "  grmps query-schema people\n  grmps query-schema events\n  grmps people query --select given_name --select 'birth.place.title as birthplace' --select 'count(events) as events'"

func (a *app) querySchemaCommand() *cobra.Command {
	return &cobra.Command{
		ValidArgsFunction: completeArg(0, completeTypes(true)),
		Use:               "query-schema TYPE",
		Short:             "List the columns, related fields and counts that query accepts, offline",
		Long:              querySchemaHelp,
		Example:           querySchemaExample,
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, err := recordType(args[0])
			if err != nil {
				return err
			}
			value, err := schema.Query(kind.Kind())
			if err != nil {
				return err
			}
			return a.outputValue(cmd, value)
		},
	}
}
