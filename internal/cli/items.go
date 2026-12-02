package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

// itemTypeHelp is the help of one type's item commands: the record ID and
// object list their examples use, the --set or --add flags of the edit-item
// example and, for types with lists that accept new items, the add-item
// summary and the flags of each add-item example.
type itemTypeHelp struct {
	id, list, edit string
	add            string
	adds           []string
}

// itemHelp lists the types with item commands. Tags have no object list.
// Notes have none either: their only list, text.tags, holds style ranges
// whose order has no meaning and which item edits would change without the
// range checks of notes edit --style.
var itemHelp = map[resource.Type]itemTypeHelp{
	resource.People: {id: "I0001", list: "alternate_names", edit: "--add citation_list=C0001", add: "Add a URL, address or surname part to a person", adds: []string{
		"--list urls --set path=https://example.org/record --set type=Web",
		"--list primary_name.surname_list --set surname=Example --set primary=false",
	}},
	resource.Families: {id: "F0001", list: "attribute_list", edit: "--set value=Example"},
	resource.Events:   {id: "E0001", list: "attribute_list", edit: "--add citation_list=C0001"},
	resource.Places: {id: "P0001", list: "alt_names", edit: "--set lang=en", add: "Add a URL, alternate name or alternate location to a place", adds: []string{
		"--list alt_names --set value=Exampleton --set lang=en",
		"--list alt_loc --set city=Exampleton --set county=Northshire --set country=Exampleland",
	}},
	resource.Sources:   {id: "S0001", list: "reporef_list", edit: "--set call_number=EX-1"},
	resource.Citations: {id: "C0001", list: "attribute_list", edit: "--set value=Example"},
	resource.Repositories: {id: "R0001", list: "urls", edit: "--set desc=Catalog", add: "Add an address or URL to a repository", adds: []string{
		"--list address_list --set city=Exampleton --set country=Exampleland",
	}},
	resource.Media: {id: "O0001", list: "attribute_list", edit: "--set value=Example"},
}

// example is an example line running the type's item command with args.
func (h itemTypeHelp) example(kind resource.Type, command, args string) string {
	return "  grmps " + kind.Name + " " + command + " " + h.id + " " + args
}

func itemsExample(kind resource.Type, help itemTypeHelp) string {
	return help.example(kind, "items", "--list "+help.list)
}

func (a *app) itemsCommand(kind resource.Type, help itemTypeHelp) *cobra.Command {
	var list string
	cmd := &cobra.Command{
		Use:     "items ID|HANDLE --list PATH",
		Short:   "List " + withArticle(kind.Singular) + "'s repeated objects with selectors for editing",
		Example: itemsExample(kind, help),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := resource.ItemPatch(kind, list, nil, nil); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				record, err := resource.NewLookup(client).Find(ctx, kind, args[0])
				if err != nil {
					return nil, err
				}
				items, err := resource.Items(kind, record, list)
				if err != nil {
					return nil, err
				}
				counts := map[string]int{}
				rows := []itemRow{}
				for _, item := range items {
					selector, err := resource.ItemSelector(item)
					if err != nil {
						return nil, err
					}
					counts[selector]++
					rows = append(rows, itemRow{Selector: selector, Record: item})
				}
				for i := range rows {
					rows[i].Unique = counts[rows[i].Selector] == 1
				}
				return itemListing{RecordRef: resource.RefOf(kind, record), List: list, Listing: resource.CompleteListing(rows)}, nil
			})
		},
	}
	cmd.Flags().StringVar(&list, "list", "", "Object-list path, e.g. "+help.list)
	requireFlags(cmd, "list")
	return cmd
}

// itemListing is a record's object list with a selector for each item.
type itemListing struct {
	resource.RecordRef
	List string `json:"list"`
	resource.Listing[itemRow]
}

// itemRow is one item with the selector that edit-item takes, and whether no other item shares it.
type itemRow struct {
	Selector string          `json:"selector"`
	Unique   bool            `json:"unique"`
	Record   resource.Object `json:"record"`
}

const editItemHelp = "Choose the item with a --select value printed by the items command; other entries are kept. A selector stops working once its item changes. --delete removes only the selected item."

func editItemExample(kind resource.Type, help itemTypeHelp) string {
	return itemsExample(kind, help) + "\n" + help.example(kind, "edit-item", "--list "+help.list+" --select sha256:... "+help.edit+" --dry-run")
}

func (a *app) editItemCommand(kind resource.Type, help itemTypeHelp) *cobra.Command {
	options := write.ItemEdit{Kind: kind}
	var input string
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "edit-item ID|HANDLE --list PATH --select SELECTOR",
		Short:       "Edit or remove one of " + withArticle(kind.Singular) + "'s repeated objects",
		Long:        editItemHelp,
		Example:     editItemExample(kind, help),
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref = args[0]
			var err error
			if options.Input, err = objectFlag(cmd, "input", input); err != nil {
				return err
			}
			if err := options.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.EditItem(ctx, options)
			})
		},
	}
	cmd.Flags().StringVar(&options.List, "list", "", "Object-list path from TYPE items")
	cmd.Flags().StringVar(&options.Selector, "select", "", "Exact sha256: selector from TYPE items")
	inputFlag(cmd, &input, "input", "Recursive item JSON patch, @FILE or @-")
	cmd.Flags().StringArrayVar(&options.Sets, "set", nil, "Set item-relative path=value (repeatable)")
	attachHandleListFlags(cmd, []string{"citation_list", "note_list"}, &options.Adds, &options.Removes)
	cmd.Flags().BoolVar(&options.Remove, "delete", false, "Remove only the selected item; exclusive with patch/list flags")
	attachReviewFlags(cmd, previewOnly, &options.DryRun, nil, "Preview changes without writing")
	requireFlags(cmd, "list")
	requireFlags(cmd, "select")
	return cmd
}
