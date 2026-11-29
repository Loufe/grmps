package resource

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
)

// StructuredQuery is the body of POST TYPE/query/ (gramps-web-api v3.26.1
// api/resources/object_query.py:96-197). Selections, conditions and sort
// columns are GOQL strings the server parses and checks with a 422; env holds
// the values that Env.NAME references in them bind, with exact numbers.
type StructuredQuery struct {
	Select    []string `json:"select,omitempty"`
	WhereExpr *string  `json:"where_expr,omitempty"`
	Env       Object   `json:"env,omitempty"`
	OrderBy   []string `json:"order_by,omitempty"`
	Limit     int      `json:"limit"`
	After     string   `json:"after,omitempty"`
	Locale    string   `json:"locale,omitempty"`
	Count     bool     `json:"count"`
}

// boundQuery is the one home of the queries grmps writes itself: values reach
// the server only through env, never spliced into the expression, so an ID or
// handle cannot change what the condition means.
func boundQuery(expression string, env Object, columns ...string) StructuredQuery {
	return StructuredQuery{Select: columns, WhereExpr: &expression, Env: env, Limit: 1000}
}

// queryEvery reads every page of a query grmps wrote, refusing a partial
// result.
func queryEvery(ctx context.Context, client *gramps.Client, kind Type, query StructuredQuery) ([]Object, error) {
	result, err := QueryRecords(ctx, client, kind, query, Paging{All: true})
	if err != nil {
		return nil, err
	}
	if !result.Complete {
		return nil, fmt.Errorf("incomplete %s query", kind.Singular)
	}
	return result.Items, nil
}

type QueryResult struct {
	Items      []Object `json:"items"`
	Count      int      `json:"count"`
	Total      *int64   `json:"total"`
	Complete   bool     `json:"complete"`
	Exhausted  bool     `json:"exhausted"`
	NextAfter  *string  `json:"next_after"`
	StartAfter string   `json:"start_after,omitempty"`
	Pages      int      `json:"pages"`
}

// QueryRecords reads the cursor pages paging's stop rule selects, from the
// query's cursor at its page size. Cursor completion is checked against totals
// when available; multi-page reads reject changing totals/repeated cursors.
func QueryRecords(ctx context.Context, client *gramps.Client, kind Type, query StructuredQuery, paging Paging) (QueryResult, error) {
	reader := queryReader{
		result:      QueryResult{Items: make([]Object, 0), StartAfter: query.After},
		seen:        map[string]bool{query.After: true},
		seenHandles: make(map[string]bool),
		count:       query.Count,
	}
	for {
		page := query
		if paging.Limit > 0 && paging.Limit-reader.result.Count < page.Limit {
			page.Limit = paging.Limit - reader.result.Count
		}
		if err := reader.readPage(ctx, client, kind, page); err != nil {
			return reader.result, err
		}
		result := reader.result
		if result.Exhausted || !paging.More(result.Count) {
			return result, nil
		}
		query.After = *result.NextAfter
	}
}

// queryReader accumulates cursor pages and checks their cursors, totals and
// handles.
type queryReader struct {
	result      QueryResult
	seen        map[string]bool
	seenHandles map[string]bool
	count       bool
}

func (r *queryReader) readPage(ctx context.Context, client *gramps.Client, kind Type, page StructuredQuery) error {
	body, err := Encode(page)
	if err != nil {
		return err
	}
	response, err := client.Do(ctx, gramps.Request{Method: "POST", Path: kind.Name + "/query/", Body: body})
	if err != nil {
		return err
	}
	var raw Object
	if err := jsoninput.Decode(response.Body, &raw); err != nil {
		return fmt.Errorf("invalid query response: %w", err)
	}
	items, ok := raw["items"].([]any)
	if !ok {
		return errors.New("query response is missing its items array")
	}
	if len(items) > page.Limit {
		return errors.New("query response exceeds the requested page size")
	}
	cursor, exists := raw["next_after"]
	if !exists {
		return errors.New("query response is missing next_after")
	}
	if err := r.recordCursor(cursor, len(items)); err != nil {
		return err
	}
	if err := r.recordTotal(response.Header.Get("X-Total-Count")); err != nil {
		return err
	}
	if err := r.addItems(items); err != nil {
		return err
	}
	result := &r.result
	result.Count = len(result.Items)
	result.Pages++
	result.Exhausted = result.NextAfter == nil
	result.Complete = result.Exhausted && result.StartAfter == ""
	if result.Total != nil && (int64(result.Count) > *result.Total || result.Complete && int64(result.Count) != *result.Total) {
		return fault.Conflict(errors.New("query cursor and total disagree; results may have changed"))
	}
	return nil
}

func (r *queryReader) recordCursor(cursor any, items int) error {
	r.result.NextAfter = nil
	if cursor == nil {
		return nil
	}
	next, ok := cursor.(string)
	if !ok || next == "" {
		return errors.New("query response has an invalid cursor")
	}
	if r.seen[next] || items == 0 {
		return fault.Conflict(errors.New("query cursor repeated or advanced without records; results may have changed"))
	}
	r.seen[next] = true
	r.result.NextAfter = &next
	return nil
}

func (r *queryReader) recordTotal(header string) error {
	if header == "" {
		if r.count {
			return errors.New("query requested count but server omitted X-Total-Count")
		}
		return nil
	}
	total, err := strconv.ParseInt(header, 10, 64)
	if err != nil || total < 0 {
		return errors.New("query returned an invalid total count")
	}
	if r.result.Total != nil && *r.result.Total != total {
		return fault.Conflict(errors.New("query total changed during pagination; repeat the query"))
	}
	r.result.Total = &total
	return nil
}

func (r *queryReader) addItems(items []any) error {
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return errors.New("query items must be objects")
		}
		if handle := Object(object).Str("handle"); handle != "" {
			if r.seenHandles[handle] {
				return errors.New("query returned a repeated record handle; results may have changed")
			}
			r.seenHandles[handle] = true
		}
		r.result.Items = append(r.result.Items, Object(object))
	}
	return nil
}

// DecodeQuery rejects unknown fields and nulls the struct cannot carry rather
// than silently omitting them; the server checks the GOQL strings.
func DecodeQuery(body []byte) (StructuredQuery, error) {
	query := StructuredQuery{Limit: 50, Count: true}
	var raw Object
	if err := jsoninput.DecodeStrict(body, &raw); err != nil {
		return query, fault.InvalidInput(err)
	}
	if raw == nil {
		return query, fault.InvalidInput(errors.New("query input must be an object"))
	}
	if err := jsoninput.DecodeStrict(body, &query); err != nil {
		return query, fault.InvalidInput(fmt.Errorf("query input: %w", err))
	}
	for key := range raw {
		if raw[key] == nil && !slices.Contains([]string{"after", "where_expr", "env", "locale"}, key) {
			return query, fault.InvalidInput(fmt.Errorf("query %s cannot be null", key))
		}
	}
	return query, nil
}
