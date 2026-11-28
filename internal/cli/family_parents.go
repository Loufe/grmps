package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const setParentHelp = "--father and --mother take a person ID or handle; an empty value clears that parent and an omitted flag leaves it unchanged. Each parent's own link to the family is updated to match; children's relationships and evidence are kept."

const setParentExample = "  grmps families set-parent F0001 --mother I0003 --dry-run\n  grmps families set-parent F0001 --father="

func (a *app) familyParentCommand() *cobra.Command {
	var options write.FamilyParentInput
	var father, mother string
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "set-parent GRAMPS_ID|HANDLE",
		Short:       "Set, clear or swap a family's parents",
		Long:        setParentHelp,
		Example:     setParentExample,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref = args[0]
			if cmd.Flags().Changed("father") {
				options.Father = &father
			}
			if cmd.Flags().Changed("mother") {
				options.Mother = &mother
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.SetFamilyParents(ctx, options)
			})
		},
	}
	cmd.Flags().StringVar(&father, "father", "", "Father ID or handle; explicit empty clears")
	cmd.Flags().StringVar(&mother, "mother", "", "Mother ID or handle; explicit empty clears")
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview family and reciprocal person changes without writing")
	return cmd
}
