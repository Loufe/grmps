package cli

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"

	"github.com/spf13/cobra"
)

// readFlags share one projection vocabulary: --keys selects stored fields
// (dotted paths reach nested ones), --omit-keys drops top-level fields,
// --profile adds readable profile sections and --extend adds linked records.
// kind is the record type whose fields --keys selects.
type readFlags struct {
	kind      resource.Type
	keys      []string
	query     []string
	profile   string
	extend    string
	omitKeys  string
	backlinks bool
}

func (f *readFlags) attach(cmd *cobra.Command, record bool) {
	cmd.Flags().StringArrayVarP(&f.query, "query", "q", nil, "API query parameter KEY=VALUE (repeatable)")
	cmd.Flags().StringVar(&f.profile, "profile", "", "Add the API's readable profile sections, comma-separated (e.g. self,families or all)")
	if record {
		cmd.Flags().StringSliceVar(&f.keys, "keys", nil, "Return only these record fields, comma-separated; dotted paths select nested fields, including inside arrays; unknown top-level fields are refused")
		cmd.Flags().StringVar(&f.omitKeys, "omit-keys", "", "Omit these top-level fields, comma-separated")
		cmd.MarkFlagsMutuallyExclusive("keys", "omit-keys")
		cmd.Flags().StringVar(&f.extend, "extend", "", "Include linked records, comma-separated (or all)")
		cmd.Flags().BoolVar(&f.backlinks, "backlinks", false, "Include the handles of records that link to each result")
	}
}

// checkKeys refuses, before any request, a --keys field the read in values
// cannot return: the server answers one with records that lack it, empty when
// it was the only field (pinned gramps-web-api api/resources/emit.py:122,136;
// see the misleading-refusals server gap). That covers a response section
// whose parameter the read does not set.
func (f *readFlags) checkKeys(values url.Values) error {
	if len(f.keys) == 0 {
		return nil
	}
	if _, err := resource.Project(resource.Object{}, f.keys); err != nil {
		return err
	}
	fields, err := schema.ReadFields(f.kind.Kind())
	if err != nil {
		return err
	}
	for _, field := range f.keys {
		root, _, _ := strings.Cut(field, ".")
		if !slices.Contains(fields, root) {
			return fault.InvalidInput(fmt.Errorf("--keys field %q is not a %s field; valid fields: %s", root, f.kind.Singular, strings.Join(fields, ", ")))
		}
		if parameter, section := schema.RequestedSections[root]; section && slices.Contains([]string{"", "false", "0"}, values.Get(parameter)) {
			return fault.InvalidInput(fmt.Errorf("--keys field %q comes back only when the read sets %s; add its flag or --query %s=VALUE", root, parameter, parameter))
		}
	}
	return nil
}

func (f *readFlags) values(cmd *cobra.Command) (url.Values, error) {
	values, err := queryValues(f.query)
	if err != nil {
		return nil, err
	}
	for _, param := range []struct{ key, flag, value string }{{"profile", "profile", f.profile}, {"extend", "extend", f.extend}, {"skipkeys", "omit-keys", f.omitKeys}} {
		if cmd.Flags().Changed(param.flag) {
			values.Set(param.key, param.value)
		}
	}
	if cmd.Flags().Changed("backlinks") {
		values.Set("backlinks", strconv.FormatBool(f.backlinks))
	}
	if err := f.checkKeys(values); err != nil {
		return nil, err
	}
	if len(f.keys) > 0 {
		roots := []string{}
		for _, field := range f.keys {
			root, _, _ := strings.Cut(field, ".")
			if !slices.Contains(roots, root) {
				roots = append(roots, root)
			}
		}
		values.Set("keys", strings.Join(roots, ","))
	}
	return values, nil
}

// summarize reports whether to shorten the output: only when the caller has
// not asked for complete records or chosen the returned fields.
func (a *app) summarize(values url.Values) bool {
	if a.raw {
		return false
	}
	for _, key := range []string{"keys", "skipkeys", "profile", "extend", "backlinks"} {
		if values.Has(key) {
			return false
		}
	}
	return true
}

func queryValues(items []string) (url.Values, error) {
	values := url.Values{}
	for _, item := range items {
		key, value, ok := strings.Cut(item, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fault.InvalidInput(fmt.Errorf("query parameter %q must be KEY=VALUE", item))
		}
		values.Add(key, value)
	}
	return values, nil
}

// defaultPageSize is the page size of every paged read.
const defaultPageSize = 50

// pageFlags are the flags of every paged read, under the one stop rule of
// resource.Paging: one page by default, pages until --limit records or the
// end, or every page with --all. They are the one home of valid paging: a
// positive page and page size, and --all with neither --page nor --limit.
type pageFlags struct{ resource.Paging }

// attach declares the flags; noun names what a page holds and numbered adds
// --page to a read whose pages have numbers.
func (f *pageFlags) attach(cmd *cobra.Command, noun string, numbered bool) {
	f.Page = 1
	positiveIntFlag(cmd, &f.Size, "page-size", defaultPageSize, strings.ToUpper(noun[:1])+noun[1:]+" per page")
	intRangeFlag(cmd.Flags(), &f.Limit, "limit", 0, 0, math.MaxInt, "must be nonnegative", "Read pages until this many "+noun+" or the end; 0 reads one page")
	cmd.Flags().BoolVar(&f.All, "all", false, "Read every page, checking that none changed")
	cmd.MarkFlagsMutuallyExclusive("all", "limit")
	boundFlag(cmd, "limit", "complete", "--all")
	if numbered {
		positiveIntFlag(cmd, &f.Page, "page", 1, "Page to start from")
		cmd.MarkFlagsMutuallyExclusive("all", "page")
	}
}

// read returns the read's paging, refusing a --query page or page size,
// which the flags own.
func (f *pageFlags) read(values url.Values) (resource.Paging, error) {
	for key, flag := range map[string]string{"page": "--page", "pagesize": "--page-size"} {
		if values.Has(key) {
			return resource.Paging{}, fault.InvalidInput(fmt.Errorf("set %s with %s, not --query", key, flag))
		}
	}
	return f.Paging, nil
}

// sortFlag is --sort, which a read sends as its sort parameter.
type sortFlag string

func (s *sortFlag) attach(cmd *cobra.Command) {
	cmd.Flags().StringVar((*string)(s), "sort", "", "Sort keys, comma-separated; prefix with - for descending")
}

func (s sortFlag) add(cmd *cobra.Command, values url.Values) {
	if cmd.Flags().Changed("sort") {
		values.Set("sort", string(s))
	}
}

func (a *app) resourceCommand(t resource.Type) *cobra.Command {
	name := t.Name
	cmd := &cobra.Command{
		Use:   name,
		Short: "Read and edit " + t.Singular + " records",
	}
	cmd.AddCommand(a.deleteCommand(t), a.recordQueryCommand(t))
	if help, ok := itemHelp[t]; ok {
		cmd.AddCommand(a.itemsCommand(t, help), a.editItemCommand(t, help), a.itemOrderCommand(t, help, true))
		if help.adds != nil {
			cmd.AddCommand(a.itemOrderCommand(t, help, false))
		}
	}
	if t.HasEvents() {
		cmd.AddCommand(a.eventSortCommand(t))
	}
	if t == resource.People {
		cmd.AddCommand(a.nativeCalculationCommand("living"), a.nativeCalculationCommand("estimated-dates"))
	}
	if t == resource.Events {
		cmd.AddCommand(a.nativeCalculationCommand("span"))
	}
	if t != resource.People && t != resource.Notes {
		cmd.AddCommand(a.mutationCommand(t, false))
	}
	if t == resource.Tags {
		cmd.AddCommand(a.tagMergeCommand())
	} else {
		cmd.AddCommand(a.mergeCommand(t))
	}
	if rule, ok := audit.DuplicateRule(t); ok {
		cmd.AddCommand(a.mergeDuplicatesCommand(t, rule))
	}
	if t == resource.Notes {
		cmd.AddCommand(a.noteNormalizeCommand())
	}
	if t == resource.Media {
		cmd.AddCommand(a.nativeImportCommand("media_archive"))
		cmd.AddCommand(a.mediaUploadCommand(), a.mediaVerifyCommand(), a.mediaReplaceCommand(), a.ocrCommand(), a.facesCommand(), a.missingMediaCommand())
		for _, variant := range []string{"original", "preview", "thumbnail", "crop", "tile"} {
			cmd.AddCommand(a.mediaDownloadCommand(variant))
		}
	}
	if schema.CanCreateJSON(t.Kind()) && t != resource.People && t != resource.Notes {
		cmd.Short = "Read, create and edit " + t.Singular + " records"
		cmd.AddCommand(a.mutationCommand(t, true))
	}
	cmd.AddCommand(a.recordListCommand(t), a.getCommand(t), a.showCommand(t))
	if extra, ok := typeCommands[t]; ok {
		cmd.Short = extra.short
		cmd.AddCommand(extra.commands(a)...)
	}
	return cmd
}

const recordListHelp = "List one page of summaries; --limit reads pages until that many records and --all reads every page. The output reports the total and whether the result is complete. --result record returns complete records instead of summaries. In --filter-rules, a rule may instead be a sub-filter with its own rules and a namespace bridge; filters rules TYPE lists the rules. Use TYPE query for GOQL expressions, or the MatchesQuery rule with --filter-rules."

func recordListExample(t resource.Type) string {
	name := t.Name
	return "  grmps " + name + " list --sort -change --page-size 10\n  grmps " + name + " list " + map[bool]string{true: "--all", false: "--tag Research --all"}[t == resource.Tags]
}

// recordListCommand lists one page, or every page, of t's records or summaries.
func (a *app) recordListCommand(t resource.Type) *cobra.Command {
	name := t.Name
	listFlags := readFlags{kind: t}
	var paging pageFlags
	var sort sortFlag
	var filter, rules, tag string
	list := &cobra.Command{
		Use:     "list",
		Short:   "List " + t.Singular + " records with totals and completeness",
		Long:    recordListHelp,
		Example: recordListExample(t),
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			values, err := listFlags.values(cmd)
			if err != nil {
				return err
			}
			read := collectionOptions{fields: listFlags.keys}
			if read.paging, err = paging.read(values); err != nil {
				return err
			}
			sort.add(cmd, values)
			if cmd.Flags().Changed("filter") {
				values.Set("filter", filter)
			}
			if cmd.Flags().Changed("filter-rules") {
				body, err := readInput(cmd, rules)
				if err != nil {
					return err
				}
				inline, err := resource.FilterInput(body)
				if err != nil {
					return err
				}
				encoded, err := resource.EncodeText(inline)
				if err != nil {
					return err
				}
				values.Set("rules", encoded)
			}
			if cmd.Flags().Changed("tag") {
				if strings.TrimSpace(tag) == "" {
					return fault.InvalidInput(errors.New("tag name is empty"))
				}
				encoded, err := resource.Encode(resource.TagFilter(tag))
				if err != nil {
					return err
				}
				values.Set("rules", string(encoded))
			}
			if a.summarize(values) {
				summary := t.Summary()
				values.Set("keys", summary.Keys)
				if summary.Profile {
					values.Set("profile", "self")
				}
				read.transform = summary.Of
			}
			err = a.collection(cmd, name+"/", values, read)
			var apiErr *gramps.APIError
			if (values.Has("gql") || values.Has("oql")) && errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity {
				return fmt.Errorf("%w (for GOQL, use grmps %s query --where-expr or the MatchesQuery rule with --filter-rules)", err, name)
			}
			if cmd.Flags().Changed("filter-rules") && errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
				// The server answers a rule its namespace lacks with a bare 404
				// (pinned gramps-web-api api/resources/filters.py:491-493; see
				// the misleading-refusals server gap).
				return fmt.Errorf("%w (a --filter-rules rule may be unavailable for its namespace; inspect with %s)", err, output.Command("filters rules", nil, name))
			}
			return err
		},
	}
	listFlags.attach(list, true)
	paging.attach(list, "records", true)
	sort.attach(list)
	list.Flags().StringVar(&filter, "filter", "", "Name of a saved Gramps filter")
	inputFlag(list, &rules, "filter-rules", "Inline filter object, @FILE or @-")
	list.Flags().StringVar(&tag, "tag", "", "Filter by tag name")
	list.MarkFlagsMutuallyExclusive("filter-rules", "tag")
	attachReadEnumCompletion(list, "/api/"+t.Name+"/")
	return list
}

// typeCommands adds commands beyond list and get to a record type.
var typeCommands = map[resource.Type]struct {
	short    string
	commands func(*app) []*cobra.Command
}{
	resource.People: {"Read, create and edit people", func(a *app) []*cobra.Command {
		return []*cobra.Command{a.peopleCreateCommand(), a.peopleEditCommand(), a.peopleReviewCommand(), a.peopleTimelineCommand(), a.nativeTimelineCommand(resource.People), a.peopleGraphCommand("ancestors"), a.peopleGraphCommand("descendants"), a.peopleGraphCommand("relationships"), a.kinshipCommand(), a.eventAttachCommand(true), a.eventDetachCommand(true), a.clearPrimaryCommand()}
	}},
	resource.Notes: {"Read, create and edit notes", func(a *app) []*cobra.Command {
		return []*cobra.Command{a.noteCreateCommand(), a.noteEditCommand(), a.notePatchCommand()}
	}},
	resource.Citations: {"Read, create, edit, attach and detach citations", func(a *app) []*cobra.Command {
		return []*cobra.Command{a.citationAttachCommand(false), a.citationAttachCommand(true)}
	}},
	resource.Events: {"Read, create, edit, attach and detach events", func(a *app) []*cobra.Command {
		return []*cobra.Command{a.eventAttachCommand(false), a.eventDetachCommand(false)}
	}},
	resource.Families: {"Read, create and edit families", func(a *app) []*cobra.Command {
		return []*cobra.Command{a.nativeTimelineCommand(resource.Families), a.familyParentCommand(), a.familyChildCommand("add"), a.familyChildCommand("remove"), a.familyChildCommand("replace"), a.familyChildOrderCommand()}
	}},
	resource.Places: {"Read, create and edit places", func(a *app) []*cobra.Command { return []*cobra.Command{a.placeTimelineCommand()} }},
}

const searchExample = "  grmps search Sample --type person\n  grmps search 'parish register' --all"

func (a *app) searchCommand() *cobra.Command {
	var flags readFlags
	var paging pageFlags
	var sort sortFlag
	var types string
	cmd := &cobra.Command{
		Use:     "search TEXT",
		Short:   "Search all records by text, with totals and completeness",
		Example: searchExample,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			values, err := flags.values(cmd)
			if err != nil {
				return err
			}
			var read collectionOptions
			if read.paging, err = paging.read(values); err != nil {
				return err
			}
			sort.add(cmd, values)
			values.Set("query", strings.Join(args, " "))
			if cmd.Flags().Changed("type") {
				values.Set("type", types)
			}
			if !a.summarize(values) {
				return a.collection(cmd, "search/", values, read)
			}
			values.Set("profile", "self")
			read.transform = resource.SummarizeSearch
			return a.collection(cmd, "search/", values, read)
		},
	}
	flags.attach(cmd, false)
	paging.attach(cmd, "results", true)
	sort.attach(cmd)
	cmd.Flags().StringVar(&types, "type", "", "Object types, comma-separated (e.g. person,family,source)")
	attachReadEnumCompletion(cmd, "/api/search/")
	return cmd
}
