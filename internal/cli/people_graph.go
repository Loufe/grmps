package cli

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/research"
)

var peopleGraphHelp = map[string]struct{ short, long, example string }{
	"ancestors": {
		short:   "List a person's ancestors, generation by generation",
		long:    "Follow recorded parent links up to --generations generations back, including adoptive and other parent relationships. The output says whether every ancestor was read or which people mark the limit.",
		example: "  grmps people ancestors I0001 --generations 3",
	},
	"descendants": {
		short:   "List a person's descendants, generation by generation",
		long:    "Follow recorded child links up to --generations generations forward, including adopted and other children. The output says whether every descendant was read or which people mark the limit.",
		example: "  grmps people descendants I0001 --generations 4 --max-people 200",
	},
	"relationships": {
		short:   "Find the shortest chain of recorded links between two people",
		long:    "Walk recorded parent, child and partner links to find the shortest path from FIRST to SECOND, up to --generations steps. To name the relationship, such as second cousin, use people kinship.",
		example: "  grmps people relationship I0001 I0002",
	},
}

func (a *app) peopleGraphCommand(direction string) *cobra.Command {
	options := resource.GraphOptions{Direction: direction}
	use := direction + " GRAMPS_ID|HANDLE"
	args := cobra.ExactArgs(1)
	if direction == "relationships" {
		use = "relationship FIRST SECOND"
		args = cobra.ExactArgs(2)
	}
	help := peopleGraphHelp[direction]
	cmd := &cobra.Command{
		Use:     use,
		Short:   help.short,
		Long:    help.long,
		Example: help.example,
		Args:    args,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				second := ""
				if len(args) > 1 {
					second = args[1]
				}
				return resource.ReadPersonGraph(ctx, resource.NewLookup(client), args[0], second, options)
			})
		},
	}
	intRangeFlag(cmd.Flags(), &options.Generations, "generations", 5, 1, 20, "must be 1–20", "Maximum generations/relationship steps (1–20)")
	intRangeFlag(cmd.Flags(), &options.MaxPeople, "max-people", 500, 1, 10000, "must be 1–10000", "Maximum people returned/read (1–10000)")
	return cmd
}

const peopleTimelineHelp = "Lists the person's own events and, unless --families=false, their spouse families' events, with undated events last. people relative-timeline also shows relatives' events. --dates takes Gregorian dates such as 1850/1/1-1900/12/31, 1850/1/1- or -1900/12/31; partial dates and ranges match when they overlap."

const peopleTimelineExample = "  grmps people timeline I0001\n  grmps people timeline I0001 --dates 1850/1/1-1900/12/31 --families=false"

func (a *app) peopleTimelineCommand() *cobra.Command {
	var families bool
	var view research.Options
	var limit int
	var fields []string
	var filter resource.TimelineFilter
	cmd := &cobra.Command{
		Use:     "timeline GRAMPS_ID|HANDLE",
		Short:   "Show a person's events in date order with roles, places and evidence",
		Long:    peopleTimelineHelp,
		Example: peopleTimelineExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := filter.Validate(); err != nil {
				return err
			}
			if err := view.Validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				result, err := research.PersonTimeline(ctx, resource.NewLookup(client), view, args[0], families, filter, limit)
				if err != nil {
					return nil, err
				}
				return projectDocument(result, fields)
			})
		},
	}
	enumFlag(cmd, &view.Evidence, "evidence", "repositories", "Evidence expansion", research.EvidenceLevels())
	countLimitFlag(cmd, &limit, 0, "Maximum timeline events to expand after chronological sorting; 0 is unbounded")
	keysFlag(cmd, &fields)
	cmd.Flags().BoolVar(&families, "families", true, "Include spouse-family events")
	cmd.Flags().BoolVar(&view.NativeDates, "native-dates", false, nativeDatesHelp)
	attachTimelineFilter(cmd, &filter)
	return cmd
}
