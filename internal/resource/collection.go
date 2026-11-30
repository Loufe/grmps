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

// Paging is the one stop rule of every paged read: one page from Page by
// default, pages from Page until Limit records or the end, and every page from
// page 1 with All, which a Limit still bounds.
type Paging struct {
	Page, Size, Limit int
	All               bool
}

// Validate refuses paging that no read can follow.
func (p Paging) Validate() error {
	switch {
	case p.Page < 1:
		return fault.InvalidInput(errors.New("page must be positive"))
	case p.Size < 1:
		return fault.InvalidInput(errors.New("page size must be positive"))
	case p.Limit < 0:
		return fault.InvalidInput(errors.New("limit must be nonnegative"))
	case p.All && p.Page != 1:
		return fault.InvalidInput(errors.New("--all reads from page 1; remove the page override"))
	}
	return nil
}

// Several reports whether the read may go past its first page.
func (p Paging) Several() bool {
	return p.All || p.Limit > 0
}

// More reports whether a read holding read records goes on to the next page.
func (p Paging) More(read int) bool {
	return p.Several() && (p.Limit == 0 || read < p.Limit)
}

// PageSize is the size of the pages a read requests. A limit below the page
// size shrinks the pages of a read from page 1; a later start page keeps the
// size, since changing it would move the page's offset.
func (p Paging) PageSize() int {
	if p.Page == 1 && p.Limit > 0 && p.Limit < p.Size {
		return p.Limit
	}
	return p.Size
}

// remaining returns how many of total records lie from the start page on.
func (p Paging) remaining(total int) int {
	if p.Page-1 > total/p.PageSize() {
		return 0
	}
	return total - (p.Page-1)*p.PageSize()
}

// settle returns whether read records from the start page are the whole
// collection of total records and, when more may follow, the page that
// continues them: the following page after one page, and after several only
// when the read ends on a page boundary.
func (p Paging) settle(total *int, read int, more bool) (complete bool, next *int) {
	complete = p.Page == 1 && total != nil && read == *total
	pages := 1
	if p.Several() {
		size := p.PageSize()
		more = more && read > 0 && read%size == 0
		pages = read / size
	}
	if more && pages <= math.MaxInt-p.Page {
		following := p.Page + pages
		next = &following
	}
	return complete, next
}

// PageOf returns the items paging selects from a complete list, whether they
// are the whole list and the page that continues them.
func PageOf[T any](items []T, p Paging) (selected []T, complete bool, next *int) {
	start := len(items) - p.remaining(len(items))
	end := start
	for end < len(items) {
		end = min(end+p.PageSize(), len(items))
		if !p.More(end - start) {
			break
		}
	}
	if p.Limit > 0 && end-start > p.Limit {
		end = start + p.Limit
	}
	total := len(items)
	complete, next = p.settle(&total, end-start, end < len(items))
	return items[start:end], complete, next
}

// ReadCollection reads every page from page 1 in pages of size.
func ReadCollection(ctx context.Context, client *gramps.Client, path string, query url.Values, size int) (Collection, error) {
	return ReadPages(ctx, client, path, query, Paging{Page: 1, Size: size, All: true})
}

// ReadPages reads the pages paging selects, keeping server totals. A read of
// several pages checks stable totals and distinct records instead of silently
// returning a truncated, overlapping or repeated page sequence.
func ReadPages(ctx context.Context, client *gramps.Client, path string, query url.Values, paging Paging) (Collection, error) {
	if err := paging.Validate(); err != nil {
		return Collection{}, err
	}
	size := paging.PageSize()
	request := maps.Clone(query)
	if request == nil {
		request = url.Values{}
	}
	request.Set("pagesize", strconv.Itoa(size))
	request, checkFilters, err := bindNamedFilterRead(ctx, client, path, request)
	if err != nil {
		return Collection{}, err
	}
	reader := collectionReader{
		result: Collection{Records: []Object{}, Page: paging.Page, PageSize: size},
		paging: paging, seen: map[string]bool{},
	}
	if paging.Several() {
		reader.hideHandle = requestHandles(request)
	}
	for page, done := paging.Page, false; !done; page++ {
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
		if done, err = reader.finished(len(records)); err != nil {
			return Collection{}, err
		}
	}
	if err := checkFilters(); err != nil {
		return Collection{}, err
	}
	return reader.result, nil
}

// requestHandles adds handles to a projected read of several pages, which
// needs them to detect overlapping pages, and reports whether they must be
// hidden again.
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

// collectionReader accumulates pages and checks their totals and records.
type collectionReader struct {
	result     Collection
	paging     Paging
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
	if r.paging.Several() && r.result.Total != nil && total != *r.result.Total {
		return fault.Conflict(errors.New("collection total changed during pagination; retry the read"))
	}
	r.result.Total = &total
	return nil
}

func (r *collectionReader) addRecord(record Object) error {
	if record == nil {
		return errors.New("collection contains a null record")
	}
	if r.paging.Several() {
		// A record is its type and handle; a history transaction has an id.
		identity := record.Str("object_type") + "/" + record.Str("handle")
		if record.Str("handle") == "" {
			if identity = "transaction/" + record.Str("id"); record.Str("id") == "" {
				return errors.New("a read of several pages needs a handle on every record")
			}
		}
		if r.seen[identity] {
			return fmt.Errorf("repeated record %s during pagination; collection changed or server ignored page", identity)
		}
		r.seen[identity] = true
		if r.hideHandle {
			delete(record, "handle")
		}
	}
	r.result.Records = append(r.result.Records, record)
	return nil
}

// finished reports whether the read stops after a page of count records,
// completing the result's totals and next-page promise. A start page past a
// known total reads as an empty, incomplete page.
func (r *collectionReader) finished(count int) (bool, error) {
	result, p := &r.result, r.paging
	read, remaining := len(result.Records), -1
	if result.Total != nil {
		remaining = p.remaining(*result.Total)
	}
	ended := count == 0 || remaining >= 0 && read >= remaining
	if p.More(read) && !ended {
		return false, nil
	}
	if p.More(read) && remaining > 0 && read != remaining {
		return false, fault.Conflict(errors.New("pagination ended before the reported total; retry the read"))
	}
	if p.Several() && ended && result.Total == nil && p.Page == 1 {
		result.Total = &read
	}
	more := !ended
	if p.Limit > 0 && read > p.Limit {
		result.Records, read, more = result.Records[:p.Limit], p.Limit, true
	} else if remaining >= 0 {
		more = read < remaining
	}
	result.Complete, result.NextPage = p.settle(result.Total, read, more)
	return true, nil
}
