package cli

import (
	"context"
	"maps"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/settings"
	"github.com/spf13/cobra"
)

const savedFilterHelp = `Find rule names and their values with filters rules TYPE; values follow the order of the rule's labels. Give the rules with --filter-rules or a whole filter with --input; the server checks them before saving. NAME cannot be changed. Preview with --dry-run, then confirm with --expect REVIEW_HASH.`

func savedFilterExample(action string) string {
	return "  grmps filters " + action + " people Samples --filter-rules '{\"rules\":[{\"name\":\"HasNameOf\",\"values\":[\"\",\"Sample\"]}]}' --dry-run"
}

const deleteFilterHelp = "Filters that use this one are deleted too, so they need --cascade and the --expect REVIEW_HASH from a --cascade preview. Deleting a missing filter changes nothing."

const deleteFilterExample = "  grmps filters delete people Samples --dry-run"

func (a *app) savedFilterCommand(action string) *cobra.Command {
	options := settings.SavedFilterOptions{Input: settings.SavedFilterInput{Action: action}}
	var input, rules, comment, function string
	var invert bool
	cmd := &cobra.Command{
		Annotations:       map[string]string{"write": "true"},
		ValidArgsFunction: completeArg(0, completeTypes(false)),
		Use:               action + " TYPE NAME",
		Short:             commandAction(action) + " a saved filter",
		Example:           savedFilterExample(action),
		Long:              savedFilterHelp,
		Args:              cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var err error
			options.Input.Namespace, err = filterNamespace(args[0])
			if err != nil {
				return err
			}
			options.Input.Name = args[1]
			options.Input.Patch = resource.Object{}
			if cmd.Flags().Changed("input") {
				body, err := readInput(cmd, input)
				if err != nil {
					return err
				}
				patch, err := resource.FilterInput(body)
				if err != nil {
					return err
				}
				maps.Copy(options.Input.Patch, patch)
			}
			if cmd.Flags().Changed("filter-rules") {
				body, err := readInput(cmd, rules)
				if err != nil {
					return err
				}
				patch, err := resource.FilterRulesPatch(body)
				if err != nil {
					return err
				}
				maps.Copy(options.Input.Patch, patch)
			}
			for key, value := range map[string]any{"comment": comment, "function": function, "invert": invert} {
				if cmd.Flags().Changed(key) {
					options.Input.Patch[key] = value
				}
			}
			if err := options.Input.Validate(); err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				result, err := settings.SavedFilter(ctx, runtime, options)
				if !options.DryRun && action != "delete" {
					result.Record = result.Record.Obj("filter")
				}
				return result, err
			})
		},
	}
	if action != "delete" {
		inputFlag(cmd, &input, "input", "Filter JSON; fields left out of an edit are kept")
		inputFlag(cmd, &rules, "filter-rules", "Inline filter JSON containing rules and optional function/invert; literal, @FILE or @-")
		cmd.Flags().StringVar(&comment, "comment", "", "Description of the saved filter")
		// The server checks the function, so the flag only completes and lists it.
		functions := schemaChoices("CustomFilterCreate", "function")
		completedString(cmd, cmd.Flags(), &function, "function", enumUsage("Logical operation", functions), completeEnum(functions, false))
		cmd.Flags().BoolVar(&invert, "invert", false, "Invert the filter results; explicit false is supported")
	} else {
		cmd.Long = deleteFilterHelp
		cmd.Example = deleteFilterExample
		cmd.Flags().BoolVar(&options.Input.Cascade, "cascade", false, "Also delete filters that use this one; needs --expect from a --cascade preview")
	}
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview definitions, changes and blockers without writing")
	return cmd
}
