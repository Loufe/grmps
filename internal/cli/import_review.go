package cli

import (
	"context"
	"fmt"
	"net/url"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/readers"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/spf13/cobra"
)

func (a *app) collectionReviewCommand() *cobra.Command {
	var compare, detail bool
	var root, scope string
	var queued, notes, excluded []string
	c := pathArgument(&cobra.Command{
		Use:     "review FILE --compare-live",
		Short:   "Compare all source people with live Ancestry IDs",
		Example: "  grmps import review tree.rmtree --compare-live --root person:1 --details",
		Long:    "Matches full Ancestry keys. Missing counts cover keyed people only. Isolated people have no parent, child or partner. Possible placeholders have only blank or [Unknown] name components. Rooted categories follow recorded parent, child and partner links. Candidates are missing people outside any supplied queues, exclusions and possible placeholders. Counts for these labels can overlap. Review relationships and source evidence before importing.",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !compare {
				return fault.InvalidInput(fmt.Errorf("--compare-live is required"))
			}
			ids, err := expandReferences(cmd, queued)
			if err != nil {
				return err
			}
			excludedIDs, err := expandReferences(cmd, excluded)
			if err != nil {
				return err
			}
			s, err := readers.Read(cmd.Context(), args[0], collection.ReadOptions{})
			if err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				lists, err := importplan.NewCoverageLists(scope, ids, excludedIDs)
				if err != nil {
					return nil, fault.InvalidInput(err)
				}
				if len(queued)+len(notes) > 0 && lists.Queued == nil {
					lists.Queued = map[string]bool{}
				}
				if len(notes) > 0 {
					records, err := resource.NewLookup(client).ResolveRecords(ctx, resource.Notes, notes)
					if err != nil {
						return nil, err
					}
					for _, n := range records {
						lists.AddNote(n.Str("gramps_id"), n.Obj("text").Str("string"), scope)
					}
				}
				live, err := resource.ReadCollection(ctx, client, "people/", url.Values{"keys": {"handle,gramps_id,attribute_list"}}, 500)
				if err != nil {
					return nil, err
				}
				return importplan.CoverageReview(s, live.Records, root, lists, detail)
			})
		}}, 0, completeFile)
	c.Flags().BoolVar(&compare, "compare-live", false, "Read all live people for comparison")
	c.Flags().BoolVar(&detail, "details", false, "Include a row for every source person")
	c.Flags().StringVar(&root, "root", "", "Source person:ID for relationship breakdown")
	c.Flags().StringArrayVar(&queued, "queued", nil, "Queued full Ancestry key, source person:ID, or @FILE list (repeatable)")
	c.Flags().StringArrayVar(&notes, "queue-note", nil, "Live note containing full keys, scoped numbers or person:ID references (repeatable)")
	c.Flags().StringArrayVar(&excluded, "excluded", nil, "Label previously excluded IDs for this report, including @FILE lists (repeatable)")
	c.Flags().StringVar(&scope, "ancestry-scope", "", "Namespace:tree for bare Ancestry numbers (notes recognize ten or more digits)")
	return c
}
