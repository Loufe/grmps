package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/spf13/cobra"
)

type queryOptions struct {
	kind    resource.Type
	query   resource.StructuredQuery
	all     bool
	maximum int
}

const recordQueryHelp = "Choose columns, linked fields and counts with --select, and filter with a GOQL --where-expr; flags replace the fields of an --input query, whose env binds the Env.NAME values an expression uses. query-schema TYPE lists the columns, the links you follow with a dot (place.title) and the collections you count with count(NAME). --all follows every page."

func (a *app) recordQueryCommand(kind resource.Type) *cobra.Command {
	options := queryOptions{kind: kind}
	var input, expression, after, locale string
	var selections, order []string
	var pageSize int
	var count bool
	cmd := &cobra.Command{
		Annotations: map[string]string{"text-style": "data"},
		Use:         "query",
		Short:       "Query chosen columns, related fields and counts",
		Long:        recordQueryHelp,
		Example:     queryExample(kind),
		Args:        cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			options.query = resource.StructuredQuery{Limit: 50, Count: true}
			if cmd.Flags().Changed("input") {
				body, err := readInput(cmd, input)
				if err != nil {
					return err
				}
				options.query, err = resource.DecodeQuery(body)
				if err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("select") {
				options.query.Select = selections
			}
			if cmd.Flags().Changed("where-expr") {
				options.query.WhereExpr = &expression
			}
			if cmd.Flags().Changed("order-by") {
				options.query.OrderBy = order
			}
			if cmd.Flags().Changed("page-size") {
				options.query.Limit = pageSize
			}
			if cmd.Flags().Changed("after") {
				options.query.After = after
			}
			if cmd.Flags().Changed("locale") {
				options.query.Locale = locale
			}
			if cmd.Flags().Changed("count") {
				options.query.Count = count
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				return resource.QueryRecords(ctx, client, options.kind, options.query, options.all, options.maximum)
			})
		},
	}
	inputFlag(cmd, &input, "input", "Complete query object, @FILE or @-")
	cmd.Flags().StringArrayVar(&selections, "select", nil, "Selection expression, relationship path or aggregate (repeatable)")
	cmd.Flags().StringVar(&expression, "where-expr", "", "GOQL (Gramps Object Query Language) condition, such as \"surname == 'Smith'\"")
	cmd.Flags().StringArrayVar(&order, "order-by", nil, "Sort column/path, prefix - for descending (repeatable)")
	cmd.Flags().StringVar(&after, "after", "", "Continue from the previous next_after cursor")
	cmd.Flags().StringVar(&locale, "locale", "", "Locale code for text sorting")
	positiveIntFlag(cmd, &pageSize, "page-size", defaultPageSize, "Server rows per cursor page (1–1000)")
	countLimitFlag(cmd, &options.maximum, 0, "Maximum returned rows; 0 is unbounded")
	cmd.Flags().BoolVar(&count, "count", true, "Request the matching total independent of cursor and limit")
	cmd.Flags().BoolVar(&options.all, "all", false, "Read every cursor page from the selected starting cursor")
	return cmd
}

// queryExample shows a structured query for a record type.
func queryExample(kind resource.Type) string {
	example := "  grmps " + kind.Name + " query --input @query.json --page-size 100 --all"
	if extra := map[resource.Type]string{
		resource.People:   "  grmps people query --select gramps_id --select 'birth.place.title as birthplace' --where-expr \"surname == 'Smith'\" --all",
		resource.Families: "  grmps families query --select gramps_id --select 'father.surname' --select 'count(children) as children'",
		resource.Events:   "  grmps events query --select gramps_id --select description --select 'place.title as place' --select 'count(citations) as citations'",
	}[kind]; extra != "" {
		example = extra + "\n" + example
	}
	return example
}
