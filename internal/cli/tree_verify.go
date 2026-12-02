package cli

import (
	"context"
	"errors"
	"io"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/spf13/cobra"
)

const treeVerifyOptionsExample = "  grmps tree verify-options"

func (a *app) treeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tree",
		Short: "Show, check and administer trees",
	}
	cmd.AddCommand(a.adminReadCommand("tree", "list"), a.adminReadCommand("tree", "get"))
	for _, action := range []string{"create", "edit", "enable", "disable"} {
		cmd.AddCommand(a.adminMutationCommand("tree", action))
	}
	settings := &cobra.Command{
		Use:   "settings",
		Short: "Show and edit a tree's own settings",
	}
	settings.AddCommand(a.adminReadCommand("tree-config", "get"), a.adminMutationCommand("tree-config", "edit"))
	cmd.AddCommand(settings)
	cmd.AddCommand(a.treeMaintenanceCommand("repair"), a.treeMaintenanceCommand("migrate"), a.treePendingCommand())
	cmd.AddCommand(a.nativeImportCommand("restore"))
	cmd.AddCommand(a.treeVerifyCommand(), &cobra.Command{
		Use:     "verify-options",
		Short:   "Show the settings tree verify accepts, with defaults",
		Example: treeVerifyOptionsExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			options, err := resource.QueryOptionSchemas(endpoint.VerifyOptionsPath, "post")
			if err != nil {
				return err
			}
			return a.outputValue(cmd, verifyOptions{Options: options, APIVersion: schema.OpenAPIVersion})
		},
	})
	return cmd
}

const treeVerifyExample = "  grmps tree verify --wait\n  grmps tree verify --severity error --fail-on error"

const treeVerifyHelp = "Runs on the server as a background job and changes nothing; it needs permission to see private records. Without --wait the job ID is returned. --severity, --type and --rule narrow the reported issues and --fail-on exits nonzero when any remain. Missing media files are checked by media missing."

func (a *app) treeVerifyCommand() *cobra.Command {
	var options endpoint.VerifyTreeOptions
	cmd := &cobra.Command{
		Use:     "verify [TREE_ID|-]",
		Short:   "Run the Gramps genealogy checks, such as impossible ages, on a tree",
		Example: treeVerifyExample,
		Long:    treeVerifyHelp,
		Args:    cobra.MaximumNArgs(1),
	}
	native := attachNativeOptions(cmd, endpoint.VerifyOptionsPath, "post", nil)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options.Tree = "-"
		if len(args) > 0 {
			options.Tree = args[0]
		}
		var err error
		options.Options, err = native.values(cmd)
		if err != nil {
			return err
		}
		if err := endpoint.ArtifactID(options.Tree); err != nil {
			return fault.InvalidInput(err)
		}
		if err := options.Selection.Validate(); err != nil {
			return fault.InvalidInput(err)
		}
		return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
			return endpoint.VerifyTree(ctx, client, options)
		})
	}
	enumFlag(cmd, &options.Selection.Severity, "severity", "", "Display only findings of this severity; implies waiting", []string{"error", "warning"})
	enumFlag(cmd, &options.Selection.Type, "type", "", "Display only findings about this record type; implies waiting", []string{"person", "family"})
	cmd.Flags().IntSliceVar(&options.Selection.Rules, "rule", nil, "Show only these rule IDs; comma-separated or repeatable; implies waiting")
	enumFlag(cmd, &options.Selection.FailOn, "fail-on", "none", "Selected finding severity that exits nonzero; implies waiting", []string{"none", "error", "warning", "any"})
	jobFlags(cmd, &options.NativeOptions, phasedJobHelp(false))
	return cmd
}

const missingMediaExample = "  grmps media missing --fail-if-missing"

const missingMediaHelp = "Each missing file is listed with its stored path, checksum and the records that use it. --fail-if-missing exits nonzero when any are missing. Restore a file with media replace --missing."

func (a *app) missingMediaCommand() *cobra.Command {
	var paging pageFlags
	var owners, fail bool
	cmd := &cobra.Command{
		Use:     "missing",
		Short:   "List media records whose file is missing on the server",
		Example: missingMediaExample,
		Long:    missingMediaHelp,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				result, err := resource.MissingMedia(ctx, client, paging.Paging, owners, a.raw)
				if err != nil {
					return nil, err
				}
				if fail && result.Count > 0 {
					return result, errors.New("missing media originals found")
				}
				return result, nil
			})
		},
	}
	paging.attach(cmd, "records", false)
	cmd.Flags().BoolVar(&owners, "owners", true, "Include the records that use each file, with crop and link details")
	cmd.Flags().BoolVar(&fail, "fail-if-missing", false, "Exit nonzero after returning missing records")
	return cmd
}

// verifyOptions is the settings tree verify accepts, from the API schema grmps was built against.
type verifyOptions struct {
	Options    []resource.Object `json:"options"`
	APIVersion string            `json:"api_version"`
}

func (r verifyOptions) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Gramps Web API", r.APIVersion))
	p.Section("Verification options", len(r.Options), func(p *output.Layout) {
		for _, option := range r.Options {
			p.Line(option.Str("name"), option.Str("description"))
		}
	})
	return p.Err()
}
