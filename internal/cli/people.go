package cli

import (
	"context"
	"io"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const peopleCreateHelp = "Create a person from name, gender and citation flags, --set assignments or a JSON patch with --input. Supply a given name or surname; gender defaults to unknown. Add birth, death and family links afterwards with events create and families commands."

const peopleCreateExample = "  grmps people create --given \"Alex Jordan\" --surname Examford --gender male\n  grmps people create --given Maria --surname Sample --name-citation C0012 \\\n    --alternate-name \"Mary|Sample\" --dry-run"

func (a *app) peopleCreateCommand() *cobra.Command {
	var options write.PersonCreate
	var given, surname, gender string
	cmd, flags := recordMutationCommand(resource.People, true, &cobra.Command{
		Use:     "create [flags]",
		Short:   "Create a person with readable names, gender and supporting citations",
		Long:    peopleCreateHelp,
		Example: peopleCreateExample,
	}, "Preview field changes without creating a person")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options.Given, options.Surname, options.Gender = changedFlag(cmd, "given", given), changedFlag(cmd, "surname", surname), changedFlag(cmd, "gender", gender)
		var err error
		if options.MutationInput, err = flags.resolve(cmd, args); err != nil {
			return err
		}
		if _, err := options.Mutation(); err != nil {
			return fault.InvalidInput(err)
		}
		return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
			return runtime.CreatePerson(ctx, options)
		}, personCreateSummary)
	}
	cmd.Flags().StringVar(&given, "given", "", "Given names")
	cmd.Flags().StringVar(&surname, "surname", "", "Surname, appended to an --input surname list")
	enumFlag(cmd, &gender, "gender", "unknown", "", nativecode.GenderNames)
	cmd.Flags().StringArrayVar(&options.AlternateNames, "alternate-name", nil, "Also Known As name as Given|Surname, appended to --input alternate names; edit-item changes its type (repeatable)")
	cmd.Flags().StringArrayVar(&options.Citations, "citation", nil, "Citation supporting the person record, as ID or handle, appended to --input citations (repeatable)")
	cmd.Flags().StringArrayVar(&options.NameCitations, "name-citation", nil, "Citation supporting the primary name, as ID or handle, appended to --input name citations (repeatable)")
	return cmd
}

// personCreateSummary identifies the created person by name and gender.
func personCreateSummary(result write.MutationResult) output.Text {
	return personCreated{Summary: resource.PersonSummary(result.Record)}
}

// personCreated is the created person's identity and basic details.
type personCreated struct {
	Summary resource.Object `json:",embed"`
}

func (r personCreated) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.Summary.Str("gramps_id"), r.Summary.Str("name"))
	p.Fields(output.Field("Gender", r.Summary.Str("gender")))
	return p.Err()
}
