package endpoint

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource"
)

// SearchIndexState is the search index's native status beside the active
// database and its object counts, whether the server is building an index it
// found unbuilt (api/resources/metadata.py:293,327) and, when the command
// observes one, a rebuild job.
type SearchIndexState struct {
	Database     any             `json:"database"`
	ObjectCounts any             `json:"object_counts"`
	Index        resource.Object `json:"index"`
	Building     any             `json:"building"`
	APIVersion   string          `json:"api_version"`
	ObservedJob  resource.Object `json:"observed_job,omitzero"`
}

func SearchIndexStatus(ctx context.Context, client *gramps.Client) (SearchIndexState, error) {
	metadata, err := ServerMetadata(ctx, client)
	if err != nil {
		return SearchIndexState{}, err
	}
	index := metadata.Obj("search").Obj("sifts")
	if index == nil || index["count"] == nil {
		return SearchIndexState{}, fmt.Errorf("server does not report search-index status (API %s)", metadata.Obj("gramps_webapi").Str("version"))
	}
	return SearchIndexState{Database: metadata["database"], ObjectCounts: metadata["object_counts"], Index: index, Building: metadata.Obj("search")["building"], APIVersion: metadata.Obj("gramps_webapi").Str("version")}, nil
}

// SearchIndexRebuildOptions selects the rebuild mode and how long to observe
// the rebuild job.
type SearchIndexRebuildOptions struct {
	Full bool
	job.NativeOptions
}

// SearchIndexRebuild reports a rebuild job: the selected mode, the job's report and, once the job completes, whether the index status was read again and that status.
type SearchIndexRebuild struct {
	Full bool `json:"full"`
	*job.Report
	StatusVerified *bool             `json:"status_verified,omitempty"`
	Status         *SearchIndexState `json:"status,omitempty"`
}

// RebuildSearchIndex dispatches the rebuild once and rereads the index status
// after it completes. It retains the report, even on error, once the rebuild
// was dispatched.
func RebuildSearchIndex(ctx context.Context, client *gramps.Client, options SearchIndexRebuildOptions) (*SearchIndexRebuild, error) {
	if err := job.ValidateMaxWait(options.MaxWait); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, options.MaxWait)
	defer cancel()
	query := url.Values{"full": {strconv.FormatBool(options.Full)}}
	operation, err := job.NativeOperation(ctx, client, client.Do, "search/index/", query, options.NativeOptions, true)
	if operation == nil {
		return nil, err
	}
	result := &SearchIndexRebuild{Full: options.Full, Report: operation.Report()}
	if err != nil || !operation.Complete {
		return result, err
	}
	status, err := SearchIndexStatus(ctx, client)
	verified := err == nil
	result.StatusVerified = &verified
	if err != nil {
		return result, err
	}
	result.Status = &status
	return result, nil
}
