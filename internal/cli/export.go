package cli

import (
	"context"
	"net/url"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/spf13/cobra"
)

type exportOptions struct {
	artifact artifactOptions
	options  resource.Object
	person   string
}

const exportListExample = "  grmps export list"

const exportOptionsExample = "  grmps export options ged7"

const exportGenerateHelp = "EXTENSION is a key from export list, such as ged7 for GEDCOM 7, ged for older GEDCOM, csv or gramps for Gramps XML; export options EXTENSION lists its filters. The server prepares the file as a background job: without --output the job ID is returned, with --output the command waits and saves the file. The tree is not changed."

const exportGenerateExample = "  grmps export generate ged7 --person-filter Ancestors --for-person I0001 --exclude-private --output ancestors.ged\n  grmps export generate csv --include-marriages=false --output people.csv"

func (a *app) exportCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export the tree or a filtered part as GEDCOM, CSV or Gramps XML",
	}
	cmd.AddCommand(&cobra.Command{
		Use:     "list",
		Short:   "List the installed export formats and their keys",
		Example: exportListExample,
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return a.get(cmd, "exporters/", nil) },
	})
	cmd.AddCommand(&cobra.Command{
		Use:     "options EXTENSION",
		Short:   "Show an export format's filters and options",
		Example: exportOptionsExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := endpoint.ArtifactID(args[0]); err != nil {
				return fault.InvalidInput(err)
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				profile, err := endpoint.ExporterProfile(ctx, client, args[0])
				if err != nil {
					return nil, err
				}
				parameters, err := resource.QueryOptionSchemas(endpoint.ExportOptionsPath, "post")
				return exporterOptions{Exporter: profile, Options: parameters, OptionSchemaAPIVersion: schema.OpenAPIVersion}, err
			})
		},
	})
	var options exportOptions
	generate := &cobra.Command{
		Use:     "generate EXTENSION",
		Short:   "Export the tree in one format, optionally filtered by person and privacy",
		Long:    exportGenerateHelp,
		Example: exportGenerateExample,
		Args:    cobra.ExactArgs(1),
	}
	native := attachNativeOptions(generate, endpoint.ExportOptionsPath, "post", []string{"gramps_id", "handle"})
	generate.RunE = func(cmd *cobra.Command, args []string) error {
		options.artifact.Kind, options.artifact.ID = "exporters", args[0]
		var err error
		options.options, err = native.values(cmd)
		if err != nil {
			return err
		}
		if err := options.artifact.Validate(); err != nil {
			return fault.InvalidInput(err)
		}
		if err := endpoint.ValidateExportSelection(options.options, options.person); err != nil {
			return fault.InvalidInput(err)
		}
		// Synchronous generation and downloads share the artifact time limit.
		return runDelivery(a, cmd, options.artifact.output, options.artifact.MaxWait, func(ctx context.Context, client *gramps.Client, claim deliverFunc) (*endpoint.ArtifactResult, error) {
			return endpoint.Artifact(ctx, client, options.artifact.ArtifactOptions, func(ctx context.Context) (url.Values, error) {
				return endpoint.ExportQuery(ctx, client, options.artifact.ID, options.options, options.person)
			}, claim)
		})
	}
	generate.Flags().StringVar(&options.person, "for-person", "", "Anchor person ID or handle for --person-filter")
	artifactFlags(generate, &options.artifact)
	cmd.AddCommand(generate)
	return cmd
}

// exporterOptions is an exporter's profile and the export options it accepts, from the API schema grmps was built against.
type exporterOptions struct {
	Exporter               resource.Object   `json:"exporter"`
	Options                []resource.Object `json:"options"`
	OptionSchemaAPIVersion string            `json:"option_schema_api_version"`
}
