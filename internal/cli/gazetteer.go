package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Loufe/grmps/internal/gazetteer"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/spf13/cobra"
)

func (a *app) cgndb() gazetteer.CGNDB {
	return gazetteer.CGNDB{BaseURL: a.env.CGNDBURL, Version: a.version, HTTP: &http.Client{Timeout: a.timeout}}
}

const gazetteerHelp = "Results match by name only, so the same name can be a town, a former name or an unrelated feature. Each shows its feature type, province, status (official, alternate or former), coordinates and record link. Check a result before copying it to a place with maps places edit."

const gazetteerSearchExample = "  grmps maps gazetteer search 'Example Falls' --province ON\n  grmps maps gazetteer search 'Example Falls' --type TOWN --limit 50"

const gazetteerGetExample = "  grmps maps gazetteer get ABCDE"

func (a *app) gazetteerCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "gazetteer",
		Short: "Look up place coordinates in the Canadian Geographical Names Database",
	}
	opts := gazetteer.SearchOptions{Limit: 20}
	search := &cobra.Command{
		Use:     "search NAME",
		Short:   "Search the Canadian Geographical Names Database by name",
		Args:    cobra.ExactArgs(1),
		Long:    gazetteerHelp,
		Example: gazetteerSearchExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Query = args[0]
			result, err := a.cgndb().Search(cmd.Context(), opts)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, result)
		},
	}
	search.Flags().StringVar(&opts.Province, "province", "", "Province or territory abbreviation (e.g. ON) or CGNDB code (e.g. 35)")
	search.Flags().StringVar(&opts.Type, "type", "", "CGNDB concise feature type code, e.g. CITY, TOWN or VILG")
	intRangeFlag(search.Flags(), &opts.Limit, "limit", opts.Limit, 1, gazetteer.MaxLimit, fmt.Sprintf("must be between 1 and %d", gazetteer.MaxLimit), fmt.Sprintf("Maximum candidates (1 to %d); complete is false when more may exist", gazetteer.MaxLimit))
	boundFlag(search, "limit", "complete")
	get := &cobra.Command{
		Use:     "get FEATURE_ID",
		Short:   "Fetch one Canadian Geographical Names Database record",
		Args:    cobra.ExactArgs(1),
		Long:    gazetteerHelp,
		Example: gazetteerGetExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			feature, err := a.cgndb().Feature(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return a.outputValue(cmd, feature)
		},
	}
	group.AddCommand(search, get)
	return group
}

// cgndbPlaceEdit fills coordinates and a reference URL from an explicitly
// selected CGNDB feature, never from a name match.
func cgndbPlaceEdit(ctx context.Context, client gazetteer.CGNDB, id string) (latitude, longitude string, link resource.Object, err error) {
	feature, err := client.Feature(ctx, id)
	if err != nil {
		return "", "", nil, err
	}
	if feature.Latitude == "" || feature.Longitude == "" {
		return "", "", nil, errors.New("CGNDB feature " + id + " has no coordinates")
	}
	return feature.Latitude.String(), feature.Longitude.String(), resource.Object{"path": feature.URL, "desc": feature.Label(), "type": "Web Home"}, nil
}
