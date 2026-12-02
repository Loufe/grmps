package cli

import (
	"context"
	"errors"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

var mapReadExamples = map[string]string{
	"media get":   "  grmps maps media get O0001",
	"media list":  "  grmps maps media list",
	"places get":  "  grmps maps places get P0001",
	"places list": "  grmps maps places list --geojson",
}

func (a *app) mapsCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "maps",
		Short: "Show and edit place coordinates and map positions of images",
	}
	for _, kind := range []resource.Type{resource.Media, resource.Places} {
		sub := &cobra.Command{
			Use:   kind.Name,
			Short: map[resource.Type]string{resource.Media: "Show and edit where images such as old maps sit on the map", resource.Places: "Show and edit place coordinates"}[kind],
		}
		for _, action := range []string{"list", "get"} {
			var limit int
			var geoJSON bool
			use := action
			args := cobra.NoArgs
			if action == "get" {
				use += " ID|HANDLE"
				args = cobra.ExactArgs(1)
			}
			cmd := &cobra.Command{
				Use:     use,
				Short:   map[string]string{"media get": "Show an image's map position", "media list": "List images with map positions", "places get": "Show a place's coordinates", "places list": "List places with their coordinates"}[kind.Name+" "+action],
				Example: mapReadExamples[kind.Name+" "+action],
				Args:    args,
				Long:    mapReadHelp(kind, action),
				RunE: func(cmd *cobra.Command, args []string) error {
					return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
						ref := ""
						if len(args) > 0 {
							ref = args[0]
						}
						if kind == resource.Media {
							return resource.MapMedia(ctx, client, ref, limit)
						}
						return resource.MapPlaces(ctx, client, ref, limit, geoJSON)
					})
				},
			}
			if action == "list" {
				countLimitFlag(cmd, &limit, "Maximum records to inspect (0 means all)")
				if kind == resource.Places {
					cmd.Flags().BoolVar(&geoJSON, "geojson", false, "Return a GeoJSON FeatureCollection with unmapped records and completeness")
				}
			}
			sub.AddCommand(cmd)
		}
		sub.AddCommand(a.mapEditCommand(kind))
		group.AddCommand(sub)
	}
	group.AddCommand(a.gazetteerCommand())
	return group
}

var mapEditExamples = map[resource.Type]string{
	resource.Media:  "  grmps maps media edit O0001 --bounds '[[43,-80],[44,-79]]' --dry-run\n  grmps maps media edit O0001 --clear --expect REVIEW_HASH",
	resource.Places: "  grmps maps places edit P0001 --latitude 43.65 --longitude -79.38 --dry-run\n  grmps maps places edit P0001 --cgndb ABCDE --citation C0001 --dry-run\n  grmps maps places edit P0001 --clear --expect REVIEW_HASH",
}

func (a *app) mapEditCommand(kind resource.Type) *cobra.Command {
	opts := write.MapEditOptions{Kind: kind, Index: -1}
	var bounds, cgndb string
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "edit ID|HANDLE",
		Short:       map[resource.Type]string{resource.Media: "Set or clear an image's map position", resource.Places: "Set or clear a place's coordinates"}[kind],
		Args:        cobra.ExactArgs(1),
		Long:        mapWriteHelp(kind),
		Example:     mapEditExamples[kind],
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Ref = args[0]
			if err := a.prepareMapEdit(cmd, &opts, bounds, cgndb); err != nil {
				return err
			}
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return runtime.EditMap(ctx, opts)
			})
		},
	}
	if kind == resource.Media {
		inputFlag(cmd, &bounds, "bounds", "Numeric JSON bounds (literal, @FILE or @-)")
		cmd.Flags().IntVar(&opts.Index, "attribute-index", -1, "Choose a map:bounds attribute by its list index")
	} else {
		cmd.Flags().StringVar(&opts.Latitude, "latitude", "", "Latitude in decimal degrees (-90 to 90)")
		cmd.Flags().StringVar(&opts.Longitude, "longitude", "", "Longitude in decimal degrees (-180 inclusive to +180 exclusive)")
		cmd.Flags().StringVar(&cgndb, "cgndb", "", "Copy coordinates and record link from this CGNDB feature ID (requires --citation)")
		cmd.Flags().StringVar(&opts.Citation, "citation", "", "Add this citation ID or handle to the place as evidence for the new coordinates")
	}
	cmd.Flags().BoolVar(&opts.Clear, "clear", false, "Explicitly remove selected georeferencing data")
	if kind == resource.Media {
		cmd.MarkFlagsOneRequired("bounds", "clear")
		cmd.MarkFlagsMutuallyExclusive("bounds", "clear")
	} else {
		cmd.MarkFlagsOneRequired("latitude", "longitude", "cgndb", "clear")
		cmd.MarkFlagsRequiredTogether("latitude", "longitude")
		cmd.MarkFlagsMutuallyExclusive("latitude", "cgndb", "clear")
		cmd.MarkFlagsMutuallyExclusive("longitude", "cgndb", "clear")
		cmd.MarkFlagsMutuallyExclusive("citation", "clear")
	}
	attachReviewFlags(cmd, expectOptional, &opts.DryRun, &opts.Expect, "Preview the record changes without writing")
	return cmd
}

func mapReadHelp(kind resource.Type, action string) string {
	text := "Coordinates are shown as decimal degrees with 8 decimal places, as Gramps formats them, alongside the stored text; places without valid coordinates are listed too."
	if kind == resource.Media {
		text = "An image's position is stored as its map:bounds attribute, [[south,west],[north,east]]; the first one is used for map tiles."
	}
	if action == "list" && kind == resource.Places {
		text += " --geojson returns a GeoJSON FeatureCollection."
	}
	return text
}
func mapWriteHelp(kind resource.Type) string {
	text := "Preview with --dry-run, then optionally confirm with --expect REVIEW_HASH."
	if kind == resource.Media {
		return text + " --bounds takes [[south,west],[north,east]] in decimal degrees; --clear removes the position. Choose one with --attribute-index when there are several."
	}
	return text + " Give --latitude and --longitude together in decimal degrees, with a --citation as evidence; --clear removes both. --cgndb copies the coordinates and record link of a feature found with maps gazetteer search."
}

func (a *app) prepareMapEdit(cmd *cobra.Command, opts *write.MapEditOptions, bounds, cgndb string) error {
	if opts.Index < -1 {
		return fault.InvalidInput(errors.New("attribute index must be nonnegative when supplied"))
	}
	if opts.Kind == resource.Media {
		if opts.Clear {
			return nil
		}
		data, err := readInput(cmd, bounds)
		if err != nil {
			return err
		}
		opts.Bounds, err = resource.MapBounds(data)
		if err != nil {
			return fault.InvalidInput(err)
		}
		return nil
	}
	if cgndb != "" {
		if opts.Citation == "" {
			return fault.InvalidInput(errors.New("--cgndb requires --citation for the reviewed gazetteer evidence"))
		}
		var err error
		opts.Latitude, opts.Longitude, opts.URL, err = cgndbPlaceEdit(cmd.Context(), a.cgndb(), cgndb)
		return err
	}
	if opts.Clear {
		return nil
	}
	var err error
	opts.Latitude, err = collection.DecimalCoordinate(opts.Latitude, true)
	if err != nil {
		return fault.InvalidInput(err)
	}
	opts.Longitude, err = collection.DecimalCoordinate(opts.Longitude, false)
	if err != nil {
		return fault.InvalidInput(err)
	}
	return nil
}
