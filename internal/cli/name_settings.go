package cli

import (
	"context"
	"errors"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/settings"
	"github.com/spf13/cobra"
)

const namesHelp = `Name formats come from the tree and the Gramps built-ins; choose one for a single name with names people edit, where 0 means the server default. Surname groups decide which surname a name is grouped under; a name's own group_as overrides them.`

func (a *app) namesCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "names",
		Short: "Show name formats and set how names are displayed and grouped",
		Long:  namesHelp,
	}
	formats := &cobra.Command{
		Use:   "formats",
		Short: "Show the available name formats",
	}
	formats.AddCommand(a.nameFormatReadCommand("list"), a.nameFormatReadCommand("get"))
	groups := &cobra.Command{
		Use:   "groups",
		Short: "Show and set which surname each surname is grouped under",
	}
	groups.AddCommand(a.nameGroupReadCommand("list"), a.nameGroupReadCommand("get"), a.nameGroupEditCommand("set"), a.nameGroupEditCommand("reset"))
	people := &cobra.Command{
		Use:   "people",
		Short: "Show a person's names and set one name's format and grouping",
	}
	people.AddCommand(a.namePeopleGetCommand(), a.nameEditCommand())
	group.AddCommand(formats, groups, people)
	return group
}

// nameFormatOptions selects the whole catalog or, with get, one format.
type nameFormatOptions struct {
	get    bool
	number int
}

const nameFormatReadHelp = "Gramps built-in formats show only their number, name and active status; the server does not report their templates."

var nameFormatReadExamples = map[string]string{
	"list": "  grmps names formats list",
	"get":  "  grmps names formats get 1",
}

func (a *app) nameFormatReadCommand(action string) *cobra.Command {
	options := nameFormatOptions{get: action == "get"}
	use, args := action, cobra.NoArgs
	if options.get {
		use += " NUMBER"
		args = cobra.ExactArgs(1)
	}
	return &cobra.Command{
		Use:     use,
		Short:   map[string]string{"list": "List the available name formats", "get": "Show one name format"}[action],
		Long:    nameFormatReadHelp,
		Example: nameFormatReadExamples[action],
		Args:    args,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				var err error
				options.number, err = strconv.Atoi(args[0])
				if err != nil {
					return fault.InvalidInput(errors.New("format number must be an integer"))
				}
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runNameFormats(ctx, client, options)
			})
		},
	}
}

// nameFormatCatalog is every name format, and what the API cannot do with them: edit the global formats or report the default preference.
type nameFormatCatalog struct {
	Formats                     []resource.Object `json:"formats"`
	Count                       int               `json:"count"`
	Complete                    bool              `json:"complete"`
	GlobalFormatEditSupported   bool              `json:"global_format_edit_supported"`
	DefaultPreferenceAdvertised bool              `json:"default_preference_advertised"`
}

type selectedNameFormat struct {
	resource.Object `json:",embed"`
}

func runNameFormats(ctx context.Context, client *gramps.Client, options nameFormatOptions) (output.Text, error) {
	catalog, err := endpoint.NameFormats(ctx, client)
	if err != nil {
		return nil, err
	}
	if options.get {
		format, err := endpoint.NameFormat(catalog, options.number)
		if err != nil {
			return nil, err
		}
		return selectedNameFormat{Object: format}, nil
	}
	return nameFormatCatalog{Formats: catalog, Count: len(catalog), Complete: true}, nil
}

// nameGroupOptions selects every mapping or, with get, one surname's group.
type nameGroupOptions struct {
	get     bool
	surname string
}

var nameGroupReadExamples = map[string]string{
	"list": "  grmps names groups list",
	"get":  "  grmps names groups get Sample",
}

func (a *app) nameGroupReadCommand(action string) *cobra.Command {
	options := nameGroupOptions{get: action == "get"}
	use, args := action, cobra.NoArgs
	if options.get {
		use += " SURNAME"
		args = cobra.ExactArgs(1)
	}
	return &cobra.Command{
		Use:     use,
		Short:   map[string]string{"list": "List the surname groups", "get": "Show which group a surname belongs to"}[action],
		Example: nameGroupReadExamples[action],
		Args:    args,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				options.surname = args[0]
				if err := endpoint.NameGroupSegment(options.surname); err != nil {
					return fault.InvalidInput(err)
				}
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runNameGroups(ctx, client, options)
			})
		},
	}
}

// nameGroupCatalog is every surname group mapping; a surname without one groups as itself.
type nameGroupCatalog struct {
	Mappings                          []resource.Object `json:"mappings"`
	Count                             int               `json:"count"`
	Complete                          bool              `json:"complete"`
	UnmappedSurnamesGroupAsThemselves bool              `json:"unmapped_surnames_group_as_themselves"`
}

func runNameGroups(ctx context.Context, client *gramps.Client, options nameGroupOptions) (output.Text, error) {
	if options.get {
		group, err := endpoint.NameGroup(ctx, client, options.surname)
		if err != nil {
			return nil, err
		}
		return group, nil
	}
	catalog, err := endpoint.NameGroups(ctx, client)
	if err != nil {
		return nil, err
	}
	return nameGroupCatalog{Mappings: catalog, Count: len(catalog), Complete: true, UnmappedSurnamesGroupAsThemselves: true}, nil
}

const nameGroupEditHelp = "Preview with --dry-run, then optionally confirm with --expect REVIEW_HASH. Surname groups are tree settings, so the change does not appear in history and cannot be undone there; the result reports the previous mapping as before."

var nameGroupEditExamples = map[string]string{
	"set":   "  grmps names groups set Sampel Sample --dry-run",
	"reset": "  grmps names groups reset Sampel --dry-run",
}

func (a *app) nameGroupEditCommand(action string) *cobra.Command {
	var options settings.NameGroupOptions
	use, args := action+" SURNAME GROUP", cobra.ExactArgs(2)
	if action == "reset" {
		use, args = "reset SURNAME", cobra.ExactArgs(1)
	}
	cmd := &cobra.Command{
		Use:         use,
		Short:       map[string]string{"set": "Group a surname under another surname", "reset": "Group a surname under itself again"}[action],
		Example:     nameGroupEditExamples[action],
		Args:        args,
		Annotations: map[string]string{"write": "true"},
		Long:        nameGroupEditHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			// No endpoint removes a mapping, so reset maps the surname to
			// itself (server gap: missing operations).
			options.Surname, options.Group = args[0], args[0]
			if action == "set" {
				options.Group = args[1]
			}
			for _, value := range []string{options.Surname, options.Group} {
				if err := endpoint.NameGroupSegment(value); err != nil {
					return fault.InvalidInput(err)
				}
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return settings.NameGroup(ctx, runtime, options)
			})
		},
	}
	attachReviewFlags(cmd, expectOptional, &options.DryRun, &options.Expect, "Preview the change without writing")
	return cmd
}

const namePeopleGetExample = "  grmps names people get I0001"

func (a *app) namePeopleGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "get ID|HANDLE",
		Short:   "Show a person's primary and alternate names in full",
		Example: namePeopleGetExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runNamePeopleGet(ctx, client, args[0])
			})
		},
	}
}

// personNames is a person's stored primary and alternate names.
type personNames struct {
	Handle         any `json:"handle"`
	GrampsID       any `json:"gramps_id"`
	PrimaryName    any `json:"primary_name"`
	AlternateNames any `json:"alternate_names"`
}

func runNamePeopleGet(ctx context.Context, client *gramps.Client, ref string) (output.Text, error) {
	person, err := resource.NewLookup(client).Find(ctx, resource.People, ref)
	if err != nil {
		return nil, err
	}
	return personNames{Handle: person["handle"], GrampsID: person["gramps_id"], PrimaryName: person["primary_name"], AlternateNames: person["alternate_names"]}, nil
}

type nameEditOptions struct {
	ref, selector, grouping, expect         string
	number                                  int
	formatSet, groupSet, clearGroup, dryRun bool
}

// settings returns the selected changes, rejecting conflicting or empty edits.
func (o nameEditOptions) settings() (endpoint.NameSettings, error) {
	settings := endpoint.NameSettings{Selector: o.selector}
	if o.clearGroup && o.groupSet {
		return settings, fault.InvalidInput(errors.New("choose --group-as or --clear-group"))
	}
	if o.formatSet {
		settings.Format = &o.number
	}
	if o.groupSet || o.clearGroup {
		grouping := o.grouping
		if o.clearGroup {
			grouping = ""
		}
		settings.Group = &grouping
	}
	if settings.Format == nil && settings.Group == nil {
		return settings, fault.InvalidInput(errors.New("provide --format-number, --group-as or --clear-group"))
	}
	return settings, fault.InvalidInput(settings.Validate())
}

const nameEditExample = "  grmps names people edit I0001 --name 1 --group-as Sample --dry-run"

const nameEditHelp = "--name chooses primary or the alternate-name index shown by names people get; the person's other names and evidence are kept. --clear-group removes only this name's own grouping. Preview with --dry-run, then optionally confirm with --expect REVIEW_HASH."

func (a *app) nameEditCommand() *cobra.Command {
	var options nameEditOptions
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "edit ID|HANDLE",
		Short:       "Set one name's display format or surname group",
		Example:     nameEditExample,
		Args:        cobra.ExactArgs(1),
		Long:        nameEditHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			options.ref = args[0]
			options.formatSet, options.groupSet = cmd.Flags().Changed("format-number"), cmd.Flags().Changed("group-as")
			if _, err := options.settings(); err != nil {
				return err
			}
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runNameEdit(ctx, runtime, options)
			})
		},
	}
	cmd.Flags().StringVar(&options.selector, "name", "primary", "primary or alternate-name index")
	cmd.Flags().IntVar(&options.number, "format-number", 0, "Installed active name format; 0 uses the server default")
	cmd.Flags().StringVar(&options.grouping, "group-as", "", "Per-name group override (empty clears)")
	cmd.Flags().BoolVar(&options.clearGroup, "clear-group", false, "Clear only the selected name's grouping override")
	attachReviewFlags(cmd, expectOptional, &options.dryRun, &options.expect, "Preview the change without writing")
	return cmd
}

func runNameEdit(ctx context.Context, runtime write.Runtime, options nameEditOptions) (write.MutationResult, error) {
	selected, err := options.settings()
	if err != nil {
		return write.MutationResult{}, err
	}
	return settings.NameSettings(ctx, runtime, settings.NameSettingsOptions{Ref: options.ref, Settings: selected, DryRun: options.dryRun, Expect: options.expect})
}
