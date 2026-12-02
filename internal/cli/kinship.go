package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

const kinshipHelp = "Uses the Gramps relationship calculator to name the closest relationship, such as second cousin, and by default every other relationship with its common ancestors. The search stops at --depth generations, so an empty result only means none was found within that bound. people relationship shows the recorded chain of links instead."

const kinshipExample = "  grmps people kinship I0001 I0002"

func (a *app) kinshipCommand() *cobra.Command {
	var options endpoint.KinshipOptions
	cmd := &cobra.Command{
		Use:     "kinship FIRST SECOND",
		Short:   "Name how two people are related and find their common ancestors",
		Long:    kinshipHelp,
		Example: kinshipExample,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				options.Raw = a.raw
				return endpoint.Kinship(ctx, client, args[0], args[1], options)
			})
		},
	}
	cmd.Flags().IntVar(&options.Depth, "depth", 15, "Maximum generations to search for a common ancestor (at least 2)")
	cmd.Flags().StringVar(&options.Locale, "locale", "", "Translation code; omitted uses the server default")
	cmd.Flags().BoolVar(&options.All, "all", true, "Include every relationship and the common ancestors' handles")
	cmd.Flags().BoolVar(&options.Ancestors, "ancestors", true, "Expand common ancestor identities with batched reads")
	return cmd
}
