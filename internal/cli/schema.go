package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

const schemaHelp = "Works without a login. Each field shows its JSON type, whether it can be empty, an example and readable values; fields with their own command, such as family links or primary events, name it. --path selects a nested field and [] its list items. Edits change only the fields they name and keep stored fields the schema does not list; the server refuses unknown input fields."

const schemaExample = "  grmps schema people --path primary_name\n  grmps schema people --path 'alternate_names[]' --depth 3\n  grmps schema events --path date"

func (a *app) schemaCommand() *cobra.Command {
	var path string
	var depth int
	cmd := &cobra.Command{
		ValidArgsFunction: completeArg(0, completeTypes(true)),
		Use:               "schema TYPE",
		Short:             "List the fields a record type accepts, with examples, offline",
		Long:              schemaHelp,
		Example:           schemaExample,
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, err := recordType(args[0])
			if err != nil {
				return err
			}
			value, err := schema.Writable(kind.Kind(), path, depth)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, value)
		},
	}
	cmd.Flags().StringVar(&path, "path", "", "Field path to inspect, e.g. primary_name or alternate_names[]")
	intRangeFlag(cmd.Flags(), &depth, "depth", 2, 1, 8, "must be between 1 and 8", "Schema levels to display, from 1 to 8")
	return cmd
}

// recordType resolves a record type argument for offline discovery commands.
func recordType(name string) (resource.Type, error) {
	kind, ok := resource.Find(name)
	if !ok {
		names := make([]string, len(resource.Types))
		for i, kind := range resource.Types {
			names[i] = kind.Name
		}
		return resource.Type{}, fault.InvalidInput(fmt.Errorf("unknown record type %q; use %s", name, strings.Join(names, ", ")))
	}
	return kind, nil
}
