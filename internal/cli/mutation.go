package cli

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

// mutationValue reports a preview, or summary with the stored record.
func mutationValue(r write.MutationResult, summary func(write.MutationResult) output.Text) write.Result {
	if r.Preview != nil {
		return write.Result{Value: r.Preview}
	}
	return write.Result{Value: summary(r), Record: r.Raw(), Outcome: r.Outcome, Diff: r.Diff}
}

// mutationSummary identifies a written record, with a null gramps_id for a tag, then the fields the write changed, the subjects it linked or detached and the record's original URLs.
type mutationSummary struct {
	Name     string   `json:"-"`
	Handle   string   `json:"handle"`
	GrampsID any      `json:"gramps_id"`
	Type     any      `json:"type,omitempty"`
	Changed  []string `json:"changed,omitzero"`
	Linked   []string `json:"linked,omitzero"`
	Detached []string `json:"detached,omitzero"`
	// URLs holds original_url, or original_urls when there are several.
	URLs            resource.Object `json:",embed"`
	linkedRecords   []write.Subject
	detachedRecords []write.Subject
}

func (r mutationSummary) WriteText(w io.Writer) error {
	p := output.NewText(w)
	id, _ := r.GrampsID.(string)
	p.Line(id, r.Name)
	p.Fields(output.Field("Type", nativecode.TypeName(r.Type)),
		output.Field("Changed fields", strings.Join(r.Changed, ", ")),
		output.Field("Original URL", r.URLs.Str("original_url")))
	if urls, ok := r.URLs["original_urls"].([]string); ok {
		renderMutationLinks(p, "Original URLs", urls)
	}
	write.RenderLinkedSubjects(p, "Linked records", r.linkedRecords)
	write.RenderLinkedSubjects(p, "Detached records", r.detachedRecords)
	return p.Err()
}

func renderMutationLinks(p *output.Layout, label string, links []string) {
	if len(links) == 0 {
		return
	}
	p.Section(label, len(links), func(p *output.Layout) {
		for _, link := range links {
			p.Line(link)
		}
	})
}

func mutationName(record resource.Object) string {
	if name := resource.NameText(record.Obj("primary_name")); name != "" {
		return name
	}
	for _, key := range []string{"name", "title", "description", "desc", "page"} {
		if value := record.Str(key); value != "" {
			return value
		}
	}
	return ""
}

// summaryOf identifies the record a mutation wrote, with its original URLs.
func summaryOf(r write.MutationResult) mutationSummary {
	urls := resource.Object{}
	resource.AddOriginalURLSummary(urls, r.Record)
	return mutationSummary{Name: mutationName(r.Record), Handle: r.Record.Str("handle"), GrampsID: r.Record["gramps_id"], URLs: urls}
}

// changedSummary identifies the record and lists its changed fields.
func changedSummary(r write.MutationResult) output.Text { return changedFields(r) }

func changedFields(r write.MutationResult) mutationSummary {
	value := summaryOf(r)
	value.Changed = []string{}
	for _, change := range r.Changes {
		value.Changed = append(value.Changed, change.Str("field"))
	}
	return value
}

// linkedSummary identifies a typed record and the subjects linked to it.
func linkedSummary(r write.MutationResult) output.Text {
	return mutationSummary{Name: mutationName(r.Record), Handle: r.Record.Str("handle"), GrampsID: r.Record["gramps_id"], Type: r.Record["type"], Linked: write.SubjectReferences(r.Linked), linkedRecords: r.Linked}
}

func (a *app) mutationCommand(kind resource.Type, create bool) *cobra.Command {
	switch kind {
	case resource.Citations:
		return a.citationMutationCommand(kind, create)
	case resource.Events:
		return a.eventMutationCommand(kind, create)
	case resource.Families:
		if create {
			return a.familyMutationCommand(kind)
		}
	}
	cmd, flags := genericMutationCommand(kind, create)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options, err := flags.resolve(cmd, args)
		if err != nil {
			return err
		}
		if err := checkMutation(options); err != nil {
			return err
		}
		return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
			return runtime.Mutate(ctx, options)
		}, recordSummary)
	}
	return cmd
}

// recordMutationFlags holds the flags every record create and edit command
// shares: typed field flags, generic edit flags and --dry-run.
type recordMutationFlags struct {
	options  write.MutationInput
	create   bool
	input    string
	friendly map[string]*string
}

const placeMutationHelp = " A place has a local name (--name) and a separate display title (--title); link its enclosing place with --link-add placeref_list."

// genericMutationCommand describes a create or edit that uses the standard record help.
func genericMutationCommand(kind resource.Type, create bool) (*cobra.Command, *recordMutationFlags) {
	verb, use := "edit", "edit GRAMPS_ID|HANDLE"
	if create {
		verb, use = "create", "create"
	} else if !kind.HasIDs() {
		use = "edit HANDLE"
	}
	cmd, flags := recordMutationCommand(kind, create, &cobra.Command{
		Use:     use,
		Short:   commandAction(verb) + " " + withArticle(kind.Singular) + " record with flags, field assignments or a JSON patch",
		Long:    mutationHelp(kind),
		Example: mutationExample(kind, create),
	}, "Resolve targets and preview every change without writing")
	if kind == resource.Places {
		cmd.Long += placeMutationHelp
		cmd.Flags().Lookup("name").Usage = "Local place name (name.value); empty clears it"
		cmd.Flags().Lookup("language").Usage = "Language of the local place name (name.lang)"
		cmd.Flags().Lookup("name-date").Usage = "Historical validity of the local name; readable date or empty to clear"
		cmd.Flags().Lookup("title").Usage = "Display title, e.g. Town, Province, Country; separate from the local name"
	}
	return cmd, flags
}

// recordMutationCommand binds the shared arguments, patch flags and preview to a record command.
func recordMutationCommand(kind resource.Type, create bool, cmd *cobra.Command, preview string) (*cobra.Command, *recordMutationFlags) {
	flags := &recordMutationFlags{options: write.MutationInput{Kind: kind}, create: create, friendly: map[string]*string{}}
	cmd.Annotations = map[string]string{"write": "true"}
	cmd.Args = cobra.ExactArgs(1)
	if create {
		cmd.Args = cobra.NoArgs
	}
	for _, flag := range slices.Sorted(maps.Keys(friendlyFields[kind])) {
		value := new(string)
		flags.friendly[flag] = value
		cmd.Flags().StringVar(value, flag, "", "Set the "+friendlyFields[kind][flag]+" field; an empty value clears text")
	}
	attachGenericEditFlags(cmd, kind, &flags.options, &flags.input)
	attachReviewFlags(cmd, previewOnly, &flags.options.DryRun, nil, preview)
	return cmd, flags
}

// mutationHelp describes the generic edits kind's records can use.
func mutationHelp(kind resource.Type) string {
	fields := resource.EditableFields(kind)
	help := "Give changes as typed flags, --set PATH=VALUE or a JSON object with --input; fields you do not mention are kept."
	if len(fields.HandleLists) > 0 {
		help += " --add and --remove change the " + choiceList(fields.HandleLists) + "."
	}
	if len(fields.LinkLists) > 0 {
		help += " --link-add, --link-remove and --link-replace change the " + choiceList(fields.LinkLists) + "."
	}
	if fields.Dates {
		help += " Dates are readable text such as 1880-03-14, about 1880, before 1900 or between 1880 and 1885; name another calendar or new-year start in parentheses, as in 1712-03-01 (Julian, Mar25)."
	}
	return help
}

// resolve returns the mutation the arguments, --input and typed field flags
// give, before any type-specific flags are applied.
func (f *recordMutationFlags) resolve(cmd *cobra.Command, args []string) (write.MutationInput, error) {
	options := f.options
	if !f.create {
		options.Ref = args[0]
	}
	var err error
	if options.Input, err = objectFlag(cmd, "input", f.input); err != nil {
		return options, err
	}
	assignments := []string{}
	for _, flag := range slices.Sorted(maps.Keys(f.friendly)) {
		if cmd.Flags().Changed(flag) {
			assignments = append(assignments, friendlyFields[options.Kind][flag]+"="+*f.friendly[flag])
		}
	}
	if len(assignments) > 0 {
		if options.Fields, err = resource.MutationPatch(options.Kind, nil, nil, assignments); err != nil {
			return options, err
		}
	}
	return options, nil
}

// checkMutation validates the complete mutation without contacting the server.
func checkMutation(options write.MutationInput) error {
	if _, err := options.Patch(); err != nil {
		return fault.InvalidInput(err)
	}
	return nil
}

// recordSummary lists the changed fields and any subjects linked to the record.
func recordSummary(r write.MutationResult) output.Text {
	value := changedFields(r)
	value.Linked, value.linkedRecords = write.SubjectReferences(r.Linked), r.Linked
	return value
}

const citationCreateHelp = " A new citation needs --source; --to attaches it to records."

func (a *app) citationMutationCommand(kind resource.Type, create bool) *cobra.Command {
	cmd, flags := genericMutationCommand(kind, create)
	var originalURL, source string
	var subjects []string
	cmd.Flags().StringVar(&originalURL, "original-url", "", "Original document’s http(s) URL; empty clears the Original URL attribute")
	cmd.Flags().StringVar(&source, "source", "", "Source ID or handle; applied after input and before sets")
	if create {
		cmd.Flags().StringArrayVar(&subjects, "to", nil, "Attach to TYPE:ID[/PATH] (default citation_list; repeatable)")
		cmd.Long += citationCreateHelp
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options, err := flags.resolve(cmd, args)
		if err != nil {
			return err
		}
		options.OriginalURL, options.Source = changedFlag(cmd, "original-url", originalURL), changedFlag(cmd, "source", source)
		citation := write.CitationCreate{MutationInput: options, To: subjects}
		if create {
			if err := citation.Validate(); err != nil {
				return err
			}
		}
		if err := checkMutation(options); err != nil {
			return err
		}
		return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
			if create {
				return runtime.CreateCitation(ctx, citation)
			}
			return runtime.Mutate(ctx, options)
		}, recordSummary)
	}
	return cmd
}

const eventCreateHelp = " A new event needs --type; --to attaches it to people or families, and --primary makes it a person's main birth or death."

func (a *app) eventMutationCommand(kind resource.Type, create bool) *cobra.Command {
	cmd, flags := genericMutationCommand(kind, create)
	fields := map[string]*string{}
	for flag, help := range map[string]string{"type": "Event type, e.g. Birth, Death or Census", "date": "Readable date or empty to clear", "place": "Place ID or handle", "description": "Event description"} {
		value := new(string)
		fields[flag] = value
		cmd.Flags().StringVar(value, flag, "", help)
	}
	var links eventLinkFlags
	if create {
		attachEventFlags(cmd, &links, true)
		cmd.Long += eventCreateHelp
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options, err := flags.resolve(cmd, args)
		if err != nil {
			return err
		}
		if options.Fields == nil {
			options.Fields = resource.Object{}
		}
		for flag, value := range fields {
			if cmd.Flags().Changed(flag) {
				options.Fields[flag] = *value
			}
		}
		if create {
			if err := links.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
		}
		if err := checkMutation(options); err != nil {
			return err
		}
		return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
			if create {
				return runtime.CreateEvent(ctx, write.EventCreate{MutationInput: options, Links: links.links()})
			}
			return runtime.Mutate(ctx, options)
		}, recordSummary)
	}
	return cmd
}

const familyCreateHelp = " --father, --mother and --child add members, and each person gains the matching link to the family."

func (a *app) familyMutationCommand(kind resource.Type) *cobra.Command {
	cmd, flags := genericMutationCommand(kind, true)
	var members write.FamilyMembers
	var relationship string
	attachFamilyFlags(cmd, &members)
	cmd.Flags().StringVar(&relationship, "relationship", "Unknown", "Parents’ relationship type; input and sets can also supply type")
	cmd.Long += familyCreateHelp
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		options, err := flags.resolve(cmd, args)
		if err != nil {
			return err
		}
		if cmd.Flags().Changed("relationship") {
			if options.Fields == nil {
				options.Fields = resource.Object{}
			}
			options.Fields["type"] = relationship
		}
		if err := members.Validate(); err != nil {
			return fault.InvalidInput(err)
		}
		if err := checkMutation(options); err != nil {
			return err
		}
		return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
			return runtime.CreateFamily(ctx, write.FamilyCreate{MutationInput: options, Members: members})
		}, recordSummary)
	}
	return cmd
}

// mutationExample shows typical create or edit commands for a record type.
func mutationExample(kind resource.Type, create bool) string {
	id := exampleID(kind)
	examples := map[resource.Type][2]string{
		resource.Families:     {"--father I0001 --mother I0002 --child I0003 --relationship Married --dry-run", "--set type=Married --dry-run"},
		resource.Events:       {"--type Birth --date 1880-03-14 --place P0001 --to person:I0001 --primary birth --dry-run", "--date 'about 1880' --dry-run"},
		resource.Places:       {"--name 'Example Falls' --title 'Example Falls, Northshire, Exampleland' --type Town --dry-run", "--link-add 'placeref_list={\"ref\":\"P0002\"}' --dry-run"},
		resource.Sources:      {"--title 'Baptisms 1870-1890' --author 'Example Parish' --dry-run", "--publication 'Example Diocesan Archives' --dry-run"},
		resource.Citations:    {"--source S0001 --page 'p. 12, entry 4' --to event:E0001 --dry-run", "--original-url https://example.org/register/42 --dry-run"},
		resource.Repositories: {"--name 'Example County Archives' --type Archive --dry-run", "--set name='Example Regional Archives' --dry-run"},
		resource.Media:        {"", "--description 'Baptism register, page 12' --dry-run"},
		resource.Tags:         {"--name Research --color '#3366cc'", "--priority 2 --dry-run"},
	}[kind]
	if create {
		return "  grmps " + kind.Name + " create " + examples[0]
	}
	return "  grmps " + kind.Name + " edit " + id + " " + examples[1]
}
