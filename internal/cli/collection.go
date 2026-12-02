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
	return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
		page, err := readCollection(ctx, client, path, query, options)
		return resource.DocumentPage[resource.Object]{Page: page}, err
	})
}

func readCollection(ctx context.Context, client *gramps.Client, path string, query url.Values, options collectionOptions) (resource.Page[resource.Object], error) {
	result, err := resource.ReadPages(ctx, client, path, query, options.paging)
	if err != nil {
		return resource.Page[resource.Object]{}, err
	}
	for i, record := range result.Records {
		if options.transform != nil {
			record = options.transform(record)
		}
		if len(options.fields) > 0 {
			if record, err = resource.Project(record, options.fields); err != nil {
				return resource.Page[resource.Object]{}, err
			}
		}
		result.Records[i] = record
	}
	page := collectionEnvelope(result, options.paging.All)
	page.Detailed = options.transform == nil && (query.Has("profile") || query.Has("extend"))
	return page, nil
}

func collectionEnvelope(result resource.Collection, all bool) resource.Page[resource.Object] {
	return pageEnvelope(result.Records, result.Total, result.Complete, resource.Paging{Page: result.Page, Size: result.PageSize, All: all}, result.NextPage)
}

// pageEnvelope reports the records a paged read selected; reading every page
// leaves no page number.
func pageEnvelope[T any](records []T, total *int, complete bool, paging resource.Paging, next *int) resource.Page[T] {
	var page *int
	if !paging.All {
		page = &paging.Page
	}
	return resource.Page[T]{Listing: resource.ListingOf(records, total, complete), Page: page, PageSize: paging.PageSize(), NextPage: next}
}
