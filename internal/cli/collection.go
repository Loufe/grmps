package cli

import (
	"context"
	"net/url"

	"github.com/spf13/cobra"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type collectionOptions struct {
	all       bool
	limit     int
	fields    []string
	transform func(resource.Object) resource.Object
}

func (a *app) collection(cmd *cobra.Command, path string, query url.Values, options collectionOptions) error {
	return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
		result, err := resource.ReadCollectionLimit(ctx, client, path, query, options.all, options.limit)
		if err != nil {
			return nil, err
		}
		for i, record := range result.Records {
			if options.transform != nil {
				record = options.transform(record)
			}
			if result.Records[i], err = projectKeys(record, options.fields); err != nil {
				return nil, err
			}
		}
		return collectionEnvelope(result, options.all), nil
	})
}

// collectionEnvelope reports a collection read; reading every page leaves no
// page number.
func collectionEnvelope(result resource.Collection, all bool) output.Collection {
	var page *int
	if !all {
		page = &result.Page
	}
	return output.Collection{Listing: resource.ListingOf(result.Records, result.Total, result.Complete), Page: page, PageSize: result.PageSize, NextPage: result.NextPage}
}
