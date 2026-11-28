package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource"
)

// SearchIndexState is the search index's native status beside the active
// database and its object counts, whether semantic search is available and,
// when the command observes one, a rebuild job.
type SearchIndexState struct {
	Database          any             `json:"database"`
	ObjectCounts      any             `json:"object_counts"`
	Index             resource.Object `json:"index"`
	SemanticAvailable any             `json:"semantic_available"`
	APIVersion        string          `json:"api_version"`
	ObservedJob       resource.Object `json:"observed_job,omitzero"`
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
	return SearchIndexState{Database: metadata["database"], ObjectCounts: metadata["object_counts"], Index: index, SemanticAvailable: metadata.Obj("server")["semantic_search"], APIVersion: metadata.Obj("gramps_webapi").Str("version")}, nil
}

func checkSemanticSearch(ctx context.Context, client *gramps.Client) error {
	metadata, err := resource.ReadJSON[resource.Object](ctx, client, "metadata/server/", nil, "server returned invalid server metadata")
	if err != nil {
		return err
	}
	available, ok := metadata.Obj("server")["semantic_search"].(bool)
	if !ok {
		return errors.New("server does not advertise semantic search capability")
	}
	if !available {
		return fmt.Errorf("semantic search is unavailable on this server (API %s)", metadata.Obj("gramps_webapi").Str("version"))
	}
	return nil
}

// SearchIndexRebuildOptions selects the index, rebuild mode and how long to
// observe the rebuild job.
type SearchIndexRebuildOptions struct {
	Full, Semantic bool
	job.NativeOptions
}

// SearchIndexRebuild reports a rebuild job: the selected index and mode, the job's report and, once the job completes, whether the index status was read again and that status.
type SearchIndexRebuild struct {
	Full     bool `json:"full"`
	Semantic bool `json:"semantic"`
	*job.Report
	StatusVerified *bool             `json:"status_verified,omitempty"`
	Status         *SearchIndexState `json:"status,omitempty"`
}

// RebuildSearchIndex checks semantic search when selected, dispatches the
// rebuild once and rereads the index status after it completes. It retains
// the report, even on error, once the rebuild was dispatched.
func RebuildSearchIndex(ctx context.Context, client *gramps.Client, options SearchIndexRebuildOptions) (*SearchIndexRebuild, error) {
	if err := job.ValidateMaxWait(options.MaxWait); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, options.MaxWait)
	defer cancel()
	if options.Semantic {
		if err := checkSemanticSearch(ctx, client); err != nil {
			return nil, err
		}
	}
	query := url.Values{"full": {strconv.FormatBool(options.Full)}, "semantic": {strconv.FormatBool(options.Semantic)}}
	operation, err := job.NativeOperation(ctx, client, client.Do, "search/index/", query, options.NativeOptions, true)
	if operation == nil {
		return nil, err
	}
	result := &SearchIndexRebuild{Full: options.Full, Semantic: options.Semantic, Report: operation.Report()}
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
