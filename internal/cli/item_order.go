package cli

import (
	"context"
	"strings"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const itemOrderHelp = "--before and --after take a selector printed by the items command; other entries are kept as they are."

func moveItemExample(kind resource.Type, help itemTypeHelp) string {
	return itemsExample(kind, help) + "\n" + help.example(kind, "move-item", "--list "+help.list+" --select sha256:... --before sha256:... --dry-run")
}

func addItemExample(kind resource.Type, help itemTypeHelp) string {
	examples := []string{}
	for _, flags := range help.adds {
		examples = append(examples, help.example(kind, "add-item", flags+" --dry-run"))
	}
	return strings.Join(examples, "\n")
}

const addItemHelp = " Without them the new item goes at the end."

const placeAddItemHelp = " Use alt_names for another name (value, lang, date) or alt_loc for a structured location (city, county, state, country, locality, parish, phone)."

func (a *app) itemOrderCommand(kind resource.Type, help itemTypeHelp, move bool) *cobra.Command {
	options := write.ItemOrder{Kind: kind, Move: move}
	verb, short, place := "add-item", help.add, "Insert"
	if move {
		verb, short, place = "move-item", "Move one of "+withArticle(kind.Singular)+"'s repeated objects before or after another", "Move"
	}
	var input string
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         verb + " ID|HANDLE --list PATH",
		Short:       short,
		Long:        itemOrderHelp,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref = args[0]
			var err error
			if options.Input, err = objectFlag(cmd, "input", input); err != nil {
				return err
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.OrderItem(ctx, options)
			})
		},
	}
	cmd.Flags().StringVar(&options.List, "list", "", "Object-list path from TYPE items")
	cmd.Flags().StringVar(&options.Position.Before, "before", "", place+" before the item with this selector")
	cmd.Flags().StringVar(&options.Position.After, "after", "", place+" after the item with this selector")
	cmd.MarkFlagsMutuallyExclusive("before", "after")
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview changes without writing")
	requireFlags(cmd, "list")
	if move {
		cmd.Use += " --select SELECTOR --before|--after SELECTOR"
		cmd.Flags().StringVar(&options.Selector, "select", "", "Selector of the item to move, from the items command")
		requireFlags(cmd, "select")
		cmd.Example = moveItemExample(kind, help)
	} else {
		cmd.Long += addItemHelp
		inputFlag(cmd, &input, "input", "New item JSON, @FILE or @-")
		cmd.Flags().StringArrayVar(&options.Sets, "set", nil, "Set new item-relative path=value (repeatable)")
		cmd.Example = addItemExample(kind, help)
		if kind == resource.Places {
			cmd.Long += placeAddItemHelp
		}
	}
	return cmd
}
