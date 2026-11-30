package grampsfake

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// queryBodyFields are the fields of the pinned query body (gramps-web-api
// v3.26.0 api/resources/object_query.py:96-197); its argument parser refuses
// any other with a 422 (api/util.py:80-100).
var queryBodyFields = []string{"select", "where_expr", "env", "order_by", "limit", "after", "locale", "count"}

// queryDiscovery answers the identity and membership queries grmps writes
// itself. It evaluates only conditions of the form COLUMN in Env.NAME, joined
// by or, and exists(children, ...) of one; anything else fails the test
// rather than being guessed at.
func (s *Server) queryDiscovery(w http.ResponseWriter, kind resource.Type, body []byte) {
	var raw resource.Object
	if err := jsoninput.Decode(body, &raw); err != nil || raw == nil {
		s.failure(w, http.StatusUnprocessableEntity, "invalid fake query body")
		return
	}
	unknown := map[string][]string{}
	for key := range raw {
		if !slices.Contains(queryBodyFields, key) {
			unknown[key] = []string{"Unknown field."}
		}
	}
	if len(unknown) > 0 {
		s.invalidArguments(w, unknown)
		return
	}
	query := resource.StructuredQuery{Limit: 50}
	if err := jsoninput.DecodeStrict(body, &query); err != nil {
		s.failure(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if query.Limit < 1 || query.Limit > 1000 {
		s.invalidArguments(w, map[string][]string{"limit": {"Must be greater than or equal to 1 and less than or equal to 1000."}})
		return
	}
	columns := []string{"handle", "gramps_id"}
	if kind == resource.Families {
		columns = append(columns, "father_handle", "mother_handle")
	}
	if len(query.Select) == 0 || len(query.OrderBy) > 0 || query.Locale != "" || slices.ContainsFunc(query.Select, func(column string) bool { return !slices.Contains(columns, column) }) {
		s.unsupportedQuery(w, fmt.Sprintf("selection %q, order %q or locale %q", query.Select, query.OrderBy, query.Locale))
		return
	}
	matches := func(resource.Object) bool { return true }
	if query.WhereExpr == nil || *query.WhereExpr == "" {
		if len(query.Env) > 0 {
			s.invalidQuery(w, "env", "'env' is only used by Env.NAME references, but there is no 'where_expr' and no 'select' or 'order_by' entry uses it")
			return
		}
	} else {
		var err error
		var invalid goqlError
		if matches, err = fakeCondition(*query.WhereExpr, kind, columns, query.Env); errors.As(err, &invalid) {
			s.invalidQuery(w, "where_expr", string(invalid))
			return
		} else if err != nil {
			s.unsupportedQuery(w, err.Error())
			return
		}
	}
	items := []resource.Object{}
	for _, record := range s.records[kind.Name] {
		if matches(record) {
			row := resource.Object{"handle": record["handle"]}
			for _, column := range query.Select {
				row[column] = record[column]
			}
			items = append(items, row)
		}
	}
	slices.SortFunc(items, func(a, b resource.Object) int { return strings.Compare(a.Str("handle"), b.Str("handle")) })
	total := len(items)
	if query.After != "" {
		index := slices.IndexFunc(items, func(row resource.Object) bool { return row.Str("handle") == query.After })
		if index < 0 {
			s.failure(w, http.StatusUnprocessableEntity, "Invalid 'after' cursor")
			return
		}
		items = items[index+1:]
	}
	var next any
	if len(items) > query.Limit {
		items = items[:query.Limit]
		next = items[len(items)-1].Str("handle")
	}
	if !slices.Contains(query.Select, "handle") {
		for _, row := range items {
			delete(row, "handle")
		}
	}
	if query.Count {
		w.Header().Set("X-Total-Count", strconv.Itoa(total))
	}
	s.encode(w, resource.Object{"items": items, "next_after": next})
}

// invalidArguments answers as the server's argument parser does, whose message
// is its messages with the punctuation stripped (api/util.py:84-100).
func (s *Server) invalidArguments(w http.ResponseWriter, fields map[string][]string) {
	parts := []string{}
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		parts = append(parts, field+": "+strings.Join(fields[field], ", "))
	}
	s.respond(w, http.StatusUnprocessableEntity, resource.Object{"error": map[string]any{
		"code":     http.StatusUnprocessableEntity,
		"message":  "json: " + strings.Join(parts, ", "),
		"messages": map[string]any{"json": fields},
	}})
}

// invalidQuery answers a GOQL refusal as the server does, under the field
// that caused it (api/resources/object_query.py:212-238).
func (s *Server) invalidQuery(w http.ResponseWriter, field, message string) {
	s.respond(w, http.StatusUnprocessableEntity, resource.Object{"error": map[string]any{
		"code": http.StatusUnprocessableEntity, "message": "Invalid '" + field + "'", "type": "invalid_query",
		"messages": map[string]any{"json": map[string][]string{field: {message}}},
	}})
}

// unsupportedQuery fails the test: the fake does not guess what a query the
// pinned server might accept means.
func (s *Server) unsupportedQuery(w http.ResponseWriter, detail string) {
	s.t.Errorf("unsupported fake query: %s", detail)
	s.failure(w, http.StatusBadRequest, "unsupported fake query: "+detail)
}

// goqlError is a GOQL refusal of a where_expr.
type goqlError string

func (e goqlError) Error() string { return string(e) }

var (
	envMembership = regexp.MustCompile(`^([a-z_]+) in Env\.([A-Za-z_][A-Za-z0-9_]*)$`)
	childExists   = regexp.MustCompile(`^exists\(children, (.+)\)$`)
)

// fakeCondition compiles expression into a record matcher.
func fakeCondition(expression string, kind resource.Type, columns []string, env resource.Object) (func(resource.Object) bool, error) {
	var terms []func(resource.Object) bool
	for term := range strings.SplitSeq(expression, " or ") {
		if inner := childExists.FindStringSubmatch(term); inner != nil && kind == resource.Families {
			child, err := fakeMembership(inner[1], []string{"handle"}, env)
			if err != nil {
				return nil, err
			}
			terms = append(terms, func(record resource.Object) bool {
				return slices.ContainsFunc(resource.List(record["child_ref_list"]), func(ref resource.Object) bool {
					return child(resource.Object{"handle": ref["ref"]})
				})
			})
			continue
		}
		match, err := fakeMembership(term, columns, env)
		if err != nil {
			return nil, err
		}
		terms = append(terms, match)
	}
	return func(record resource.Object) bool {
		return slices.ContainsFunc(terms, func(term func(resource.Object) bool) bool { return term(record) })
	}, nil
}

// fakeMembership compiles COLUMN in Env.NAME, refusing an unknown or scalar
// Env value with GOQL's messages (gramps-object-query-language 0.5.12
// query_lang.py _EnvSubstituter and _translate_compare).
func fakeMembership(term string, columns []string, env resource.Object) (func(resource.Object) bool, error) {
	parts := envMembership.FindStringSubmatch(term)
	if parts == nil || !slices.Contains(columns, parts[1]) {
		return nil, fmt.Errorf("condition %q", term)
	}
	value, found := env[parts[2]]
	if !found {
		known := []string{}
		for _, name := range slices.Sorted(maps.Keys(env)) {
			known = append(known, "Env."+name)
		}
		if len(known) == 0 {
			known = append(known, "none")
		}
		return nil, goqlError(fmt.Sprintf("unknown Env value: Env.%s (known: %s)", parts[2], strings.Join(known, ", ")))
	}
	values, ok := value.([]any)
	if !ok {
		return nil, goqlError(fmt.Sprintf("Env.%s is a single value; 'in' needs a list, e.g. handle == Env.%s", parts[2], parts[2]))
	}
	column := parts[1]
	return func(record resource.Object) bool {
		return record[column] != nil && slices.Contains(values, record[column])
	}, nil
}
