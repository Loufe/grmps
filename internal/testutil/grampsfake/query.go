package grampsfake

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// queryDiscovery implements the narrow internal native discovery queries.
func (s *Server) queryDiscovery(w http.ResponseWriter, kind resource.Type, body []byte) {
	query := resource.StructuredQuery{Limit: 50}
	if err := jsoninput.DecodeStrict(body, &query); err != nil {
		s.failure(w, 422, err.Error())
		return
	}
	if query.Limit < 1 || query.Limit > 1000 {
		const message = "Must be greater than or equal to 1 and less than or equal to 1000."
		s.respond(w, http.StatusUnprocessableEntity, resource.Object{"error": map[string]any{
			"code":     http.StatusUnprocessableEntity,
			"message":  "json: limit: " + message,
			"messages": map[string]any{"json": map[string][]string{"limit": {message}}},
		}})
		return
	}
	if query.WhereExpr != nil || len(query.Where) != 1 {
		s.failure(w, 400, "unsupported fake identity query")
		return
	}
	ids := slices.Equal(query.Select, []any{"handle", "gramps_id"}) && query.Where[0].Str("column") == "gramps_id" && query.Where[0].Str("op") == "in"
	parents := kind == resource.Families && slices.Equal(query.Select, []any{"handle", "father_handle", "mother_handle"}) && query.Where[0]["or"] != nil
	members := kind == resource.Families && slices.Equal(query.Select, []any{"handle"}) && query.Where[0]["or"] != nil
	if !ids && !parents && !members {
		s.failure(w, 400, "unsupported fake discovery query")
		return
	}
	items := []resource.Object{}
	for _, record := range s.records[kind.Name] {
		matches, err := fakeDiscoveryCondition(record, query.Where[0])
		if err != nil {
			s.failure(w, 400, err.Error())
			return
		}
		if matches {
			row := resource.Object{}
			for _, column := range query.Select {
				name := column.(string)
				row[name] = record[name]
			}
			items = append(items, row)
		}
	}
	slices.SortFunc(items, func(a, b resource.Object) int { return strings.Compare(a.Str("handle"), b.Str("handle")) })
	total := len(items)
	if query.After != "" {
		index := slices.IndexFunc(items, func(row resource.Object) bool { return row.Str("handle") == query.After })
		if index < 0 {
			s.failure(w, 400, "invalid fake discovery cursor")
			return
		}
		items = items[index+1:]
	}
	var next any
	if len(items) > query.Limit {
		items = items[:query.Limit]
		next = items[len(items)-1].Str("handle")
	}
	if query.Count {
		w.Header().Set("X-Total-Count", strconv.Itoa(total))
	}
	s.encode(w, resource.Object{"items": items, "next_after": next})
}

func fakeDiscoveryCondition(record, condition resource.Object) (bool, error) {
	if exists := condition.Obj("exists"); exists != nil {
		if exists.Str("relationship") != "children" {
			return false, fmt.Errorf("unsupported fake discovery relationship")
		}
		conditions := resource.List(exists["where"])
		if len(conditions) != 1 {
			return false, fmt.Errorf("unsupported fake child membership condition")
		}
		for _, child := range resource.List(record["child_ref_list"]) {
			matches, err := fakeDiscoveryCondition(resource.Object{"handle": child["ref"]}, conditions[0])
			if err != nil || matches {
				return matches, err
			}
		}
		return false, nil
	}
	for _, name := range []string{"and", "or"} {
		if value, found := condition[name]; found {
			children := value.([]any)
			result := name == "and"
			for _, child := range children {
				matches, err := fakeDiscoveryCondition(record, resource.Object(child.(map[string]any)))
				if err != nil {
					return false, err
				}
				if name == "and" {
					result = result && matches
				} else {
					result = result || matches
				}
			}
			return result, nil
		}
	}
	column := condition.Str("column")
	if !slices.Contains([]string{"handle", "gramps_id", "father_handle", "mother_handle"}, column) {
		return false, fmt.Errorf("unsupported fake discovery column %s", column)
	}
	switch condition.Str("op") {
	case "eq":
		return reflect.DeepEqual(record[column], condition["value"]), nil
	case "in":
		return slices.Contains(condition["value"].([]any), record[column]), nil
	default:
		return false, fmt.Errorf("unsupported fake discovery operator")
	}
}
