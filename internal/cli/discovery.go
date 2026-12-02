package cli

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

func filterNamespace(value string) (string, error) {
	kind, ok := resource.Find(strings.ToLower(value))
	if !ok || kind == resource.Tags {
		return "", fault.InvalidInput(errors.New("filter type must be a Gramps record type other than tags"))
	}
	return kind.Name, nil
}

const filtersListExample = "  grmps filters list people"

const filtersGetExample = "  grmps filters get people Samples"

const filtersRulesExample = "  grmps filters rules people"

func (a *app) filtersCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "filters",
		Short: "Find filter rules and manage saved filters",
	}
	list := &cobra.Command{
		ValidArgsFunction: completeArg(0, completeTypes(false)),
		Use:               "list [TYPE]",
		Short:             "List saved filters, for one record type or all",
		Example:           filtersListExample,
		Args:              cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			namespace := ""
			if len(args) > 0 {
				var err error
				namespace, err = filterNamespace(args[0])
				if err != nil {
					return err
				}
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runFilterDiscovery(ctx, client, namespace, "list", a.raw)
			})
		},
	}
	get := &cobra.Command{
		ValidArgsFunction: completeArg(0, completeTypes(false)),
		Use:               "get TYPE NAME",
		Short:             "Show a saved filter's rules",
		Example:           filtersGetExample,
		Args:              cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			namespace, err := filterNamespace(args[0])
			if err != nil {
				return err
			}
			return a.get(cmd, "filters/"+namespace+"/"+url.PathEscape(args[1]), nil)
		},
	}
	rules := &cobra.Command{
		ValidArgsFunction: completeArg(0, completeTypes(false)),
		Use:               "rules TYPE",
		Short:             "List the rules available for a record type and the values each needs",
		Example:           filtersRulesExample,
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			namespace, err := filterNamespace(args[0])
			if err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runFilterDiscovery(ctx, client, namespace, "rules", a.raw)
			})
		},
	}
	root.AddCommand(list, get, rules, a.savedFilterCommand("create"), a.savedFilterCommand("edit"), a.savedFilterCommand("delete"))
	return root
}

// filterList is one namespace's saved filters.
type filterList struct {
	Namespace string               `json:"namespace"`
	Filters   []savedFilterSummary `json:"filters"`
}

type filterNamespaces struct {
	Namespaces []filterList `json:"namespaces"`
}

type filterRules struct {
	Namespace string `json:"namespace"`
	Rules     any    `json:"rules"`
}

// savedFilterSummary retains native field values and counts the rules.
type savedFilterSummary struct {
	Name      any `json:"name"`
	Comment   any `json:"comment"`
	Function  any `json:"function"`
	Invert    any `json:"invert"`
	RuleCount int `json:"rule_count"`
}

// runFilterDiscovery returns the native response for raw output, every
// namespace's filters without a namespace, or one namespace's filters or rules.
func runFilterDiscovery(ctx context.Context, client *gramps.Client, namespace, action string, raw bool) (output.Text, error) {
	resp, err := client.Get(ctx, "filters/"+namespace, nil)
	if err != nil {
		return nil, err
	}
	var result resource.Object
	if err := jsoninput.Decode(resp.Body, &result); err != nil {
		return nil, err
	}
	if raw {
		return result, nil
	}
	if namespace == "" {
		groups := []filterList{}
		for _, key := range slices.Sorted(maps.Keys(result)) {
			groups = append(groups, filterList{Namespace: key, Filters: savedFilterSummaries(result.Obj(key))})
		}
		return filterNamespaces{Namespaces: groups}, nil
	}
	if action == "rules" {
		return filterRules{Namespace: namespace, Rules: result["rules"]}, nil
	}
	return filterList{Namespace: namespace, Filters: savedFilterSummaries(result)}, nil
}

func savedFilterSummaries(result resource.Object) []savedFilterSummary {
	filters := []savedFilterSummary{}
	for _, filter := range resource.List(result["filters"]) {
		filters = append(filters, savedFilterSummary{Name: filter["name"], Comment: filter["comment"], Function: filter["function"], Invert: filter["invert"], RuleCount: len(resource.List(filter["rules"]))})
	}
	return filters
}

const typesListExample = "  grmps types list event_types"

const typesMapExample = "  grmps types map event_types"

func (a *app) typesCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "types",
		Short: "List built-in and custom type values, such as event types",
	}
	var kind string
	var localized bool
	list := &cobra.Command{
		Use:     "list [DATATYPE]",
		Short:   "List the built-in and custom values of a type, or the available types",
		Example: typesListExample,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			datatype := ""
			if len(args) > 0 {
				datatype = args[0]
				if err := validDatatype(datatype); err != nil {
					return err
				}
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return endpoint.DiscoverTypes(ctx, client, kind, datatype, localized)
			})
		},
	}
	enumFlag(list, &kind, "kind", "all", "", []string{"all", "default", "custom"})
	list.Flags().BoolVar(&localized, "localized", false, "Translate built-in names to the current locale")
	mapping := &cobra.Command{
		Use:     "map DATATYPE",
		Short:   "Show the built-in numeric values and names of a type",
		Example: typesMapExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validDatatype(args[0]); err != nil {
				return err
			}
			return a.get(cmd, endpoint.TypeValuesPath("default", args[0])+"/map", nil)
		},
	}
	root.AddCommand(list, mapping)
	return root
}
func validDatatype(datatype string) error {
	if datatype == "." || datatype == ".." || strings.ContainsAny(datatype, "/\\") {
		return fault.InvalidInput(errors.New("invalid datatype"))
	}
	return nil
}
