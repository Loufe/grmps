package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

const capabilitiesHelp = "Reports version differences and the API operations and fields that changed. tested_versions is true only when the server runs the Gramps Web API and Gramps minor releases the CLI was tested against; matching operations alone do not prove that writes behave correctly."

const capabilitiesExample = "  grmps capabilities"

func (a *app) capabilitiesCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "capabilities",
		Short:   "Compare the server's versions and API with those this CLI was tested against",
		Long:    capabilitiesHelp,
		Example: capabilitiesExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return endpoint.Capabilities(ctx, client)
			})
		},
	}
}
