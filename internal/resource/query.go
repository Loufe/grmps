package resource

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
)

// StructuredQuery uses the native API grammar. Selection strings can traverse
// relationships, assign aliases and count related records; conditions retain
// exact literal numbers and support nested native Boolean/exists expressions.
type StructuredQuery struct {
	Select    []any        `json:"select,omitempty"`
	Where     []Object     `json:"where,omitempty"`
	WhereExpr *string      `json:"where_expr,omitempty"`
	OrderBy   []QueryOrder `json:"order_by,omitempty"`
	Limit     int          `json:"limit"`
	After     string       `json:"after,omitempty"`
	Locale    string       `json:"locale,omitempty"`
	Count     bool         `json:"count"`
}

type QueryOrder struct {
	Column    string `json:"column"`
	Direction string `json:"direction"`
}

// Validate bounds condition nesting. The server checks the rest of the query
// grammar with a 422 (gramps-web-api v3.23.1 api/resources/object_query.py),
// but recurses through nested conditions without a depth limit
// (object_query.py:554-603; see the query-nesting server gap).
func (q StructuredQuery) Validate() error {
	for i, condition := range q.Where {
		if err := checkQueryDepth(condition, 0); err != nil {
			return fault.InvalidInput(fmt.Errorf("where[%d]: %w", i, err))
		}
	}
	return nil
}

func checkQueryDepth(node Object, depth int) error {
	if depth > 100 {
		return errors.New("query conditions exceed 100 nesting levels")
	}
	children := List(node["and"])
	children = append(children, List(node["or"])...)
	if not := node.Obj("not"); not != nil {
		children = append(children, not)
	}
	if exists := node.Obj("exists"); exists != nil {
		children = append(children, List(exists["where"])...)
	}
	for _, child := range children {
		if err := checkQueryDepth(child, depth+1); err != nil {
			return err
		}
	}
	return nil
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

// QueryRecords never takes the write lock. Cursor completion is checked against
// totals when available; all-page reads reject changing totals/repeated cursors.
func QueryRecords(ctx context.Context, client *gramps.Client, kind Type, query StructuredQuery, all bool, maximum int) (QueryResult, error) {
	reader := queryReader{
		result:      QueryResult{Items: make([]Object, 0), StartAfter: query.After},
		seen:        map[string]bool{query.After: true},
		seenHandles: make(map[string]bool),
		count:       query.Count,
	}
	if err := query.Validate(); err != nil {
		return reader.result, err
	}
	for {
		page := query
		if maximum > 0 && maximum-reader.result.Count < page.Limit {
			page.Limit = maximum - reader.result.Count
		}
		if err := reader.readPage(ctx, client, kind, page); err != nil {
			return reader.result, err
		}
		result := reader.result
		if !all || result.Exhausted || maximum > 0 && result.Count >= maximum {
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

// DecodeQuery rejects unsupported top-level options rather than silently
// omitting them. Native column/selection objects retain their complete shape.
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
		if raw[key] == nil && key != "after" && key != "where_expr" && key != "locale" {
			return query, fault.InvalidInput(fmt.Errorf("query %s cannot be null", key))
		}
	}
	for i := range query.OrderBy {
		if query.OrderBy[i].Direction == "" {
			query.OrderBy[i].Direction = "asc"
		}
	}
	return query, nil
}
