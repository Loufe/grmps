package resource

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
)

type Collection struct {
	Records        []Object
	Total          *int
	Complete       bool
	Page, PageSize int
	NextPage       *int
}

// ReadCollection reads every page from page 1 at the query's page size. It
// checks stable totals and distinct handles instead of silently returning a
// truncated, overlapping or repeated page sequence.
func ReadCollection(ctx context.Context, client *gramps.Client, path string, query url.Values) (Collection, error) {
	request := maps.Clone(query)
	if request == nil {
		request = url.Values{}
	}
	request.Set("page", "1")
	return ReadCollectionLimit(ctx, client, path, request, true, 0)
}

// ReadCollectionLimit reads one page, or every page from the beginning. It
// stops pagination at a client bound and retains server totals. Bounded
// exhaustive reads have no resumable next-page promise.
func ReadCollectionLimit(ctx context.Context, client *gramps.Client, path string, query url.Values, all bool, limit int) (Collection, error) {
	page, size, err := collectionPaging(query, all, limit)
	if err != nil {
		return Collection{}, err
	}
	request := maps.Clone(query)
	request.Set("pagesize", strconv.Itoa(size))
	request, checkFilters, err := bindNamedFilterRead(ctx, client, path, request)
	if err != nil {
		return Collection{}, err
	}
	reader := collectionReader{
		result: Collection{Records: []Object{}, Page: page, PageSize: size},
		all:    all, limit: limit, seen: map[string]bool{},
	}
	if all {
		reader.hideHandle = requestHandles(request)
	}
	for done := false; !done; page++ {
		request.Set("page", strconv.Itoa(page))
		response, err := client.Get(ctx, path, request)
		if err != nil {
			return Collection{}, err
		}
		records, err := reader.addPage(response)
		if err != nil {
			return Collection{}, err
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Message: fmt.Sprintf("Read page %d: %d records (%d accumulated)", page, len(records), len(reader.result.Records))})
		if done, err = reader.finished(page, len(records)); err != nil {
			return Collection{}, err
		}
	}
	if err := checkFilters(); err != nil {
		return Collection{}, err
	}
	return reader.result, nil
}

// collectionPaging validates the requested page and returns the server page
// size to request.
func collectionPaging(query url.Values, all bool, limit int) (page, size int, err error) {
	page, err = strconv.Atoi(query.Get("page"))
	if err != nil || page < 1 {
		return 0, 0, errors.New("page must be positive")
	}
	size, err = strconv.Atoi(query.Get("pagesize"))
	if err != nil || size < 1 {
		return 0, 0, errors.New("pagesize must be positive")
	}
	if all && page != 1 {
		return 0, 0, errors.New("--all reads from page 1; remove the page override")
	}
	// Changing a one-page request's size also changes its offset. Exhaustive
	// reads start at page 1, so only those can safely use smaller server pages.
	if all && limit > 0 && size > limit {
		size = limit
	}
	return page, size, nil
}

// requestHandles adds handles to a projected exhaustive read, which needs them
// to detect overlapping pages, and reports whether they must be hidden again.
func requestHandles(request url.Values) bool {
	hide := false
	if keys := request.Get("keys"); keys != "" && !slices.Contains(strings.Split(keys, ","), "handle") {
		request.Set("keys", keys+",handle")
		hide = true
	}
	if omitted := strings.Split(request.Get("skipkeys"), ","); slices.Contains(omitted, "handle") {
		omitted = slices.DeleteFunc(omitted, func(key string) bool { return key == "handle" })
		request.Set("skipkeys", strings.Join(omitted, ","))
		hide = true
	}
	return hide
}

// collectionReader accumulates pages and checks their totals and handles.
type collectionReader struct {
	result     Collection
	all        bool
	limit      int
	hideHandle bool
	seen       map[string]bool
}

func (r *collectionReader) addPage(response *gramps.Response) ([]Object, error) {
	records, err := DecodeJSON[[]Object](response.Body, "expected a JSON array of records")
	if err != nil {
		return nil, err
	}
	if err := r.recordTotal(response.Header.Get("X-Total-Count")); err != nil {
		return nil, err
	}
	for _, record := range records {
		if err := r.addRecord(record); err != nil {
			return nil, err
		}
	}
	if r.result.Total != nil && len(r.result.Records) > *r.result.Total {
		return nil, errors.New("pagination returned more records than the reported total")
	}
	return records, nil
}

func (r *collectionReader) recordTotal(header string) error {
	if header == "" {
		return nil
	}
	total, err := strconv.Atoi(header)
	if err != nil || total < 0 {
		return fmt.Errorf("invalid X-Total-Count %q", header)
	}
	if r.all && r.result.Total != nil && total != *r.result.Total {
		return fault.Conflict(errors.New("collection total changed during pagination; retry the read"))
	}
	r.result.Total = &total
	return nil
}

func (r *collectionReader) addRecord(record Object) error {
	if record == nil {
		return errors.New("collection contains a null record")
	}
	if r.all {
		handle := record.Str("handle")
		if handle == "" {
			return errors.New("exhaustive read needs a handle on every record")
		}
		identity := record.Str("object_type") + "/" + handle
		if r.seen[identity] {
			return fmt.Errorf("repeated handle %s during pagination; collection changed or server ignored page", handle)
		}
		r.seen[identity] = true
		if r.hideHandle {
			delete(record, "handle")
		}
	}
	r.result.Records = append(r.result.Records, record)
	return nil
}

// finished reports whether the read stops after this page, completing the
// result's totals and next-page promise.
func (r *collectionReader) finished(page, count int) (bool, error) {
	result := &r.result
	if r.limit > 0 && len(result.Records) >= r.limit {
		result.Records = result.Records[:r.limit]
		result.Complete, _ = onePage(result.Total, result.Page, result.PageSize, len(result.Records))
		return true, nil
	}
	if !r.all {
		result.Complete, result.NextPage = onePage(result.Total, page, result.PageSize, count)
		return true, nil
	}
	if count != 0 && (result.Total == nil || len(result.Records) != *result.Total) {
		return false, nil
	}
	if result.Total != nil && len(result.Records) != *result.Total {
		return false, fault.Conflict(errors.New("pagination ended before the reported total; retry the read"))
	}
	if result.Total == nil {
		total := len(result.Records)
		result.Total = &total
	}
	result.Complete = true
	return true, nil
}

// onePage reports whether a page of count records holds the whole collection:
// page 1 holding every record of a known total. It promises the following page
// when the total or a nonempty page shows that more records may remain.
func onePage(total *int, page, size, count int) (complete bool, next *int) {
	complete = total != nil && page == 1 && count == *total
	if total != nil {
		lastPage := *total / size
		if *total%size != 0 {
			lastPage++
		}
		if page >= lastPage {
			return complete, nil
		}
	} else if count == 0 || page == math.MaxInt {
		return complete, nil
	}
	following := page + 1
	return complete, &following
}
