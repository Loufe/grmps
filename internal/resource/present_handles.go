package resource

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
)

// StoredBatch reads full native records fresh in bounded, exhaustive batches.
// Allowed missing handles retain native omission/privacy semantics and become
// nil without another request. Other omissions are checked directly: only an
// HTTP 404 becomes nil. Malformed or incomplete results stop the entire read.
// A nonnil query applies to batch reads; omitted handles are still checked
// with a plain record read.
func StoredBatch(ctx context.Context, client *gramps.Client, kind Type, handles, allowedMissing []string, query url.Values) (map[string]Object, error) {
	requested, err := requestedHandles(handles)
	if err != nil {
		return nil, err
	}
	optional, err := requestedHandles(allowedMissing)
	if err != nil {
		return nil, err
	}
	for _, handle := range optional {
		if !slices.Contains(requested, handle) {
			return nil, fmt.Errorf("allowed missing handle %s was not requested", handle)
		}
	}
	records := map[string]Object{}
	for chunk := range slices.Chunk(requested, 64) {
		read, err := readHandleChunk(ctx, client, kind, chunk, query, "Read %d %s targets in a batch")
		if err != nil {
			return nil, err
		}
		for _, handle := range chunk {
			if record := read[handle]; record != nil {
				records[handle] = record
				continue
			}
			if slices.Contains(optional, handle) {
				records[handle] = nil
				continue
			}
			record, err := Stored(ctx, client, kind, handle)
			if err != nil && !IsNotFound(err) {
				return nil, err
			}
			if record != nil && record.Str("handle") != handle {
				return nil, fmt.Errorf("read returned an unrequested %s %s", kind.Singular, record.Str("handle"))
			}
			records[handle] = record
		}
	}
	return records, nil
}

// readHandleChunk reads one bounded handle batch. Unrequested or repeated
// records are errors; omitted handles are absent from the result.
func readHandleChunk(ctx context.Context, client *gramps.Client, kind Type, chunk []string, query url.Values, message string) (map[string]Object, error) {
	observe.Emit(ctx, observe.Event{Kind: "batch", Message: fmt.Sprintf(message, len(chunk), kind.Name)})
	request := maps.Clone(query)
	if request == nil {
		request = url.Values{}
	}
	request.Set("handles", strings.Join(chunk, ","))
	request.Set("pagesize", "1000")
	collection, err := ReadCollection(ctx, client, kind.Name+"/", request)
	if err != nil {
		return nil, err
	}
	records := map[string]Object{}
	for _, record := range collection.Records {
		handle := record.Str("handle")
		if !slices.Contains(chunk, handle) {
			return nil, fmt.Errorf("batch returned an unrequested %s %s", kind.Singular, handle)
		}
		if _, repeated := records[handle]; repeated {
			return nil, fmt.Errorf("batch returned duplicate %s %s", kind.Singular, handle)
		}
		records[handle] = record
	}
	return records, nil
}

func requestedHandles(handles []string) ([]string, error) {
	requested := []string{}
	seen := map[string]bool{}
	for _, handle := range handles {
		if !PathSegment(handle, ",") {
			return nil, fmt.Errorf("invalid batch handle %q", handle)
		}
		if !seen[handle] {
			requested = append(requested, handle)
			seen[handle] = true
		}
	}
	return requested, nil
}

// PathSegment reports whether value can be sent as one native URL path
// segment: nonempty, not "." or "..", with no slash, backslash or forbidden byte.
func PathSegment(value, forbidden string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, "/\\"+forbidden)
}
