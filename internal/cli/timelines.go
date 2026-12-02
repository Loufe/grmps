package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/resource/research"
	"github.com/spf13/cobra"
)

func attachTimelineFilter(cmd *cobra.Command, filter *resource.TimelineFilter) {
	cmd.Flags().StringVar(&filter.Dates, "dates", "", "Gregorian Y/M/D-Y/M/D range or open Y/M/D- / -Y/M/D")
	enumListFlag(cmd, &filter.Classes, "event-classes", nil, "Event categories (union)", resource.EventCategories())
	cmd.Flags().StringSliceVar(&filter.Events, "events", nil, "Event type names to include (union with categories)")
	cmd.Flags().BoolVar(&filter.DiscardEmpty, "discard-empty", false, "Omit text-only, empty and unknown-year dates")
}

const nativeTimelineHelp = "Uses the Gramps Web timeline, which adds ages and relationship labels for each member's events. Filter with --dates, --event-classes and --events."

const nativeTimelineExample = "  grmps families timeline F0001\n  grmps families timeline F0001 --event-classes vital,family"

const relativeTimelineHelp = "Uses the Gramps Web timeline, which places relatives' births, deaths and family milestones in the person's lifetime and labels each relationship, for relatives within --ancestors and --offspring generations. Add other relatives' events with --relative-event-classes or --relative-events. people timeline shows only the person's own and family events with full evidence."

const relativeTimelineExample = "  grmps people relative-timeline I0001\n  grmps people relative-timeline I0001 --relative-event-classes vital,residence"

func (a *app) nativeTimelineCommand(kind resource.Type) *cobra.Command {
	var options endpoint.NativeTimelineOptions
	use := "timeline GRAMPS_ID|HANDLE"
	if kind == resource.People {
		use = "relative-timeline GRAMPS_ID|HANDLE"
	}
	cmd := &cobra.Command{
		Use:     use,
		Short:   "Show the events of a family's members in date order, with ages",
		Long:    nativeTimelineHelp,
		Example: nativeTimelineExample,
		Args:    cobra.ExactArgs(1),
	}
	if kind == resource.People {
		cmd.Short = "Show a person's events alongside their relatives' events, with ages and relationships"
		cmd.Long = relativeTimelineHelp
		cmd.Example = relativeTimelineExample
	}
	native := attachNativeOptions(cmd, "/api/"+kind.Name+"/{handle}/timeline", "get", []string{"keys", "skipkeys", "strip", "page", "pagesize"})
	cmd.Flags().Lookup("events").Usage = "Exact event types to include, in a union with --event-classes"
	cmd.Flags().Lookup("event-classes").Usage = "Exact category union: vital,family,religious,vocational,academic,travel,legal,residence,other,custom"
	cmd.Flags().Lookup("dates").Usage = "Gregorian Y/M/D-Y/M/D range or open Y/M/D- / -Y/M/D; no wildcards"
	countLimitFlag(cmd, &options.Limit, "Maximum filtered events returned; 0 is unbounded")
	cmd.Flags().BoolVar(&options.NativeDates, "native-dates", false, nativeDatesHelp)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var err error
		options.Options, err = native.values(cmd)
		if err != nil {
			return err
		}
		if err := options.Validate(kind); err != nil {
			return err
		}
		return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
			return endpoint.NativeTimeline(ctx, client, kind, args[0], options)
		})
	}
	attachReadEnumCompletion(cmd, "/api/"+kind.Name+"/{handle}/timeline")
	return cmd
}

const placeTimelineHelp = "Lists every event recorded at the place with roles, dates and evidence, oldest first with undated events last. --descendants adds events at places within it, such as streets in a town."

const placeTimelineExample = "  grmps places timeline P0001\n  grmps places timeline P0001 --descendants --dates 1850/1/1-1900/12/31"

func (a *app) placeTimelineCommand() *cobra.Command {
	var options research.PlaceTimelineOptions
	var view research.Options
	cmd := &cobra.Command{
		Use:     "timeline GRAMPS_ID|HANDLE",
		Short:   "Show events at a place, and optionally at places within it, in date order",
		Long:    placeTimelineHelp,
		Example: placeTimelineExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := options.Validate(); err != nil {
				return err
			}
			if err := view.Validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return research.PlaceTimeline(ctx, resource.NewLookup(client), view, args[0], options)
			})
		},
	}
	attachTimelineFilter(cmd, &options.Filter)
	cmd.Flags().BoolVar(&options.Descendants, "descendants", false, "Include events at child locations recursively")
	intRangeFlag(cmd.Flags(), &options.MaxPlaces, "max-places", 1000, 1, 10000, "must be 1–10000", "Maximum places inspected (1–10000)")
	boundFlag(cmd, "max-places", "scope_complete")
	countLimitFlag(cmd, &options.Limit, "Maximum events expanded after filtering and sorting; 0 is unbounded")
	cmd.Flags().BoolVar(&view.NativeDates, "native-dates", false, nativeDatesHelp)
	enumFlag(cmd, &view.Evidence, "evidence", "repositories", "Evidence expansion", research.EvidenceLevels())
	return cmd
}
