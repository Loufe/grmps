package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const peopleEditHelp = "Change only the fields you supply; everything else, including the chosen birth and death events and their order, is kept, and an edit that would change those choices is refused. Names and citations are added unless you use a removal flag. --ancestry-id and --familysearch-id record external identities that import matching uses to recognize this person."

const peopleEditExample = "  grmps people edit I0001 --given \"Alex Jordan\" --gender male --dry-run\n  grmps people edit I0001 --alternate-name \"Jordan|Examford\" --name-citation C0012\n  grmps people edit I0001 --remove-citation C0013\n  grmps people edit I0001 --familysearch-id TEST-123 --ancestry-id 100:1030:200"

func (a *app) peopleEditCommand() *cobra.Command {
	var options write.PersonEdit
	var given, surname, gender string
	cmd, flags := recordMutationCommand(resource.People, false, &cobra.Command{
		Use:     "edit GRAMPS_ID|HANDLE [flags]",
		Short:   "Change selected fields of a person",
		Long:    peopleEditHelp,
		Example: peopleEditExample,
	}, "Preview selected changes without updating the person")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var err error
		if options.Generic, err = flags.resolve(cmd, args); err != nil {
			return err
		}
		options.Given, options.Surname, options.Gender = changedFlag(cmd, "given", given), changedFlag(cmd, "surname", surname), changedFlag(cmd, "gender", gender)
		if err := options.Validate(); err != nil {
			return err
		}
		return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
			return runtime.EditPerson(ctx, options)
		})
	}
	cmd.Flags().StringVar(&given, "given", "", "Replace given names (empty clears them)")
	cmd.Flags().StringVar(&surname, "surname", "", "Replace the primary surname component (empty clears it)")
	enumFlag(cmd, &gender, "gender", "", "", schema.GenderNames)
	cmd.Flags().StringArrayVar(&options.AddAliases, "alternate-name", nil, "Add an Also Known As name as Given|Surname; edit-item changes its type (repeatable)")
	cmd.Flags().StringArrayVar(&options.RemoveAliases, "remove-alternate-name", nil, "Remove a matching alternate name as Given|Surname (repeatable)")
	cmd.Flags().StringArrayVar(&options.Citations, "citation", nil, "Add a person citation by ID or handle (repeatable)")
	cmd.Flags().StringArrayVar(&options.RemoveCitations, "remove-citation", nil, "Remove a person citation by ID or handle (repeatable)")
	cmd.Flags().StringArrayVar(&options.NameCitations, "name-citation", nil, "Add a primary name citation by ID or handle (repeatable)")
	cmd.Flags().StringArrayVar(&options.RemoveNameCitations, "remove-name-citation", nil, "Remove a primary name citation by ID or handle (repeatable)")
	cmd.Flags().StringVar(&options.AncestryID, "ancestry-id", "", "Add a full Ancestry person:namespace:tree ID; conflicting IDs stop the edit")
	cmd.Flags().StringVar(&options.FamilySearchID, "familysearch-id", "", "Add a FamilySearch Family Tree person ID (e.g. TEST-123)")
	return cmd
}
