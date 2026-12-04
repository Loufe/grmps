package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

// familyChildHelp holds the short, long and example help for each child action.
var familyChildHelp = map[string]struct{ short, long, example string }{
	"add": {
		short:   "Add a child to a family",
		long:    "The child also gains the family as a parent family. The link defaults to birth relationships; give others, such as {\"frel\":\"Adopted\"}, with --input. Adding a child twice changes nothing; use replace-child to edit an existing link.",
		example: "  grmps families add-child F0001 I0003 --dry-run\n  grmps families add-child F0001 I0004 --input '{\"frel\":\"Adopted\",\"mrel\":\"Birth\"}'",
	},
	"replace": {
		short:   "Change a child's link to a family, such as its relationship type",
		long:    "--input gives the link fields to change, such as {\"mrel\":\"Stepchild\"}, or a new ref to move the link to another person; other fields and evidence are kept. --match picks one link when the child appears more than once.",
		example: "  grmps families replace-child F0001 I0003 --input '{\"mrel\":\"Stepchild\"}' --dry-run",
	},
	"remove": {
		short:   "Remove a child from a family",
		long:    "The child also loses the family as a parent family; other relationships and evidence are kept. --match picks one link when the child appears more than once.",
		example: "  grmps families remove-child F0001 I0003 --dry-run",
	},
}

func (a *app) familyChildCommand(action string) *cobra.Command {
	options := write.FamilyChildInput{Action: action}
	var input, match string
	help := familyChildHelp[action]
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         action + "-child FAMILY_ID|HANDLE CHILD_ID|HANDLE",
		Short:       help.short,
		Example:     help.example,
		Long:        help.long,
		Args:        cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref, options.Child = args[0], args[1]
			var err error
			if options.Input, err = objectFlag(cmd, "input", input); err != nil {
				return err
			}
			if options.Match, err = objectFlag(cmd, "match", match); err != nil {
				return err
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.EditFamilyChild(ctx, options)
			})
		},
	}
	if action != "remove" {
		inputFlag(cmd, &input, "input", "Child link fields as JSON, @FILE or @-")
	}
	inputFlag(cmd, &match, "match", "Additional selector fields as JSON|@FILE|@-; child argument supplies ref")
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview child references and reciprocal edits without writing")
	return cmd
}

func (a *app) familyChildOrderCommand() *cobra.Command {
	var review write.Review
	cmd := &cobra.Command{
		Use:         "reorder-children FAMILY_ID|HANDLE CHILD_ID|HANDLE...",
		Short:       "Put a family's existing children in a reviewed order",
		Long:        "List every current child once, in the intended order. Each child link keeps its relationship, citations and notes. A family with multiple links to the same child needs those links reviewed first. Preview with --dry-run and apply with its --expect review hash.",
		Example:     "  grmps families reorder-children F0001 I0003 I0002 --dry-run",
		Args:        cobra.MinimumNArgs(2),
		Annotations: map[string]string{"write": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.ReorderFamilyChildren(ctx, args[0], args[1:], review)
			})
		},
	}
	attachReviewFlags(cmd, expectRequired, &review.DryRun, &review.Expect, "Preview the new child order without writing")
	return cmd
}
