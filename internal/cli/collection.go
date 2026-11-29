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
	paging    resource.Paging
	fields    []string
	transform func(resource.Object) resource.Object
}

func (a *app) collection(cmd *cobra.Command, path string, query url.Values, options collectionOptions) error {
	return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
		result, err := resource.ReadPages(ctx, client, path, query, options.paging)
		if err != nil {
			return nil, err
		}
		for i, record := range result.Records {
			if options.transform != nil {
				record = options.transform(record)
			}
			if len(options.fields) > 0 {
				if record, err = resource.Project(record, options.fields); err != nil {
					return nil, err
				}
			}
			result.Records[i] = record
		}
		return collectionEnvelope(result, options.paging.All), nil
	})
}

// collectionEnvelope reports a collection read; reading every page leaves no
// page number.
func collectionEnvelope(result resource.Collection, all bool) output.Collection[resource.Object] {
	return pageEnvelope(result.Records, result.Total, result.Complete, resource.Paging{Page: result.Page, Size: result.PageSize, All: all}, result.NextPage)
}

// pageEnvelope reports the records a paged read selected; reading every page
// leaves no page number.
func pageEnvelope[T any](records []T, total *int, complete bool, paging resource.Paging, next *int) output.Collection[T] {
	var page *int
	if !paging.All {
		page = &paging.Page
	}
	return output.Collection[T]{Listing: resource.ListingOf(records, total, complete), Page: page, PageSize: paging.PageSize(), NextPage: next}
}
