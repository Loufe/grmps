package grampsfake

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// change is one record state transition in a native history transaction.
type change struct {
	kind          resource.Type
	before, after resource.Object
}

// commit appends a native history transaction with complete states. Native
// transaction types are TXNADD 0, TXNUPD 1 and TXNDEL 2.
func (s *Server) commit(description string, changes []change) {
	if len(changes) == 0 {
		return
	}
	id := len(s.transactions) + 1
	number := func(n int) json.Number { return json.Number(strconv.Itoa(n)) }
	timestamp := number(1_700_000_000 + id)
	rows := []any{}
	first := s.changes + 1
	for _, item := range changes {
		s.changes++
		transType, state := 1, item.after
		if item.before == nil {
			transType = 0
		}
		if item.after == nil {
			transType, state = 2, item.before
		}
		rows = append(rows, map[string]any{"id": number(s.changes), "obj_class": resource.Class(item.kind), "trans_type": number(transType), "obj_handle": state.Str("handle"), "ref_handle": nil, "timestamp": timestamp, "old_data": nativeData(item.kind, item.before), "new_data": nativeData(item.kind, item.after)})
	}
	s.transactions = append(s.transactions, resource.Object{"id": number(id), "connection": map[string]any{"id": number(1), "user_id": "Test", "timestamp": timestamp}, "description": description, "first": number(first), "last": number(s.changes), "undo": false, "timestamp": timestamp, "changes": rows})
}

// nativeData returns a change side as the server stores it; a missing side,
// an add's old state or a delete's new one, reads as {} (gramps-web-api
// v3.26.0 undodb.py:119-122).
func nativeData(kind resource.Type, record resource.Object) any {
	if record == nil {
		return map[string]any{}
	}
	return map[string]any(NativeState(kind, record))
}

// historyQuery validates native history parameters and returns the selected
// states and pagination.
func (s *Server) historyQuery(w http.ResponseWriter, r *http.Request, allowed ...string) (query url.Values, old, new bool, ok bool) {
	query = r.URL.Query()
	for key := range query {
		if !slices.Contains(append([]string{"old", "new"}, allowed...), key) {
			s.failure(w, 400, "unsupported fake history query: "+key)
			return nil, false, false, false
		}
	}
	for _, key := range []string{"old", "new"} {
		if value := query.Get(key); value != "" && value != "true" && value != "false" {
			s.failure(w, 422, "invalid fake history flag: "+key)
			return nil, false, false, false
		}
	}
	if sort := query.Get("sort"); query.Has("sort") && sort != "id" && sort != "-id" {
		s.failure(w, 400, "unsupported fake history sort")
		return nil, false, false, false
	}
	return query, query.Get("old") == "true", query.Get("new") == "true", true
}

// historyView copies a transaction or change row with only the requested states.
func historyView(row resource.Object, old, new bool) resource.Object {
	view := clone(row)
	strip := func(change resource.Object) {
		if !old {
			delete(change, "old_data")
		}
		if !new {
			delete(change, "new_data")
		}
	}
	if changes, found := view["changes"]; found {
		for _, change := range changes.([]any) {
			strip(resource.Object(change.(map[string]any)))
		}
	} else {
		strip(view)
	}
	return view
}

func (s *Server) historyList(w http.ResponseWriter, r *http.Request, _ []byte) {
	query, old, new, ok := s.historyQuery(w, r, "page", "pagesize", "sort", "before_id", "after_id")
	if !ok {
		return
	}
	bounds := map[string]int{}
	for _, key := range []string{"before_id", "after_id"} {
		if query.Has(key) {
			value, err := strconv.Atoi(query.Get(key))
			if err != nil || value < 0 {
				s.failure(w, 422, "invalid fake history bound: "+key)
				return
			}
			bounds[key] = value
		}
	}
	rows := []resource.Object{}
	for _, transaction := range s.transactions {
		id, _ := strconv.Atoi(transaction.Str("id"))
		if before, found := bounds["before_id"]; found && id >= before {
			continue
		}
		if after, found := bounds["after_id"]; found && id <= after {
			continue
		}
		rows = append(rows, historyView(transaction, old, new))
	}
	if query.Get("sort") == "-id" {
		slices.Reverse(rows)
	}
	s.page(w, query, rows)
}

func (s *Server) historyTransaction(w http.ResponseWriter, r *http.Request, _ []byte) {
	_, old, new, ok := s.historyQuery(w, r)
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 || id > len(s.transactions) {
		s.failure(w, 404, "Transaction "+r.PathValue("id")+" not found")
		return
	}
	view := historyView(s.transactions[id-1], old, new)
	// The detail endpoint serializes through UndoTransactionSchema, which
	// omits description. The list endpoint sends the raw transaction rows.
	delete(view, "description")
	s.encode(w, view)
}

// objectHistory lists one record's own changes with their transaction IDs.
func (s *Server) objectHistory(w http.ResponseWriter, r *http.Request, _ []byte) {
	query, old, new, ok := s.historyQuery(w, r, "page", "pagesize", "sort")
	if !ok {
		return
	}
	class, handle := r.PathValue("class"), r.PathValue("handle")
	kind, found := resource.Find(strings.ToLower(class))
	if !found || class != resource.Class(kind) {
		s.failure(w, 422, "Unknown object class: "+class)
		return
	}
	rows := []resource.Object{}
	for _, transaction := range s.transactions {
		for _, item := range resource.List(transaction["changes"]) {
			if item.Str("obj_class") == class && item.Str("obj_handle") == handle {
				row := historyView(item, old, new)
				row["connection"], row["transaction_id"] = transaction["connection"], transaction["id"]
				rows = append(rows, row)
			}
		}
	}
	if query.Get("sort") == "-id" {
		slices.Reverse(rows)
	}
	s.page(w, query, rows)
}

type nativeClassPath struct {
	parts []string
	class string
}

var nativeClassPaths sync.Map

// NativeState models class annotations in native receipts/history while the
// fake record endpoints expose rendered JSON. Returned states own their JSON.
func NativeState(kind resource.Type, record resource.Object) resource.Object {
	if record == nil {
		return nil
	}
	state := clone(record)
	paths, found := nativeClassPaths.Load(kind.Name)
	if !found {
		description, err := schema.Writable(kind.Kind(), "", 8)
		if err != nil {
			panic(err)
		}
		computed := []nativeClassPath{}
		for _, field := range description.Fields {
			if field.Constant != nil && *field.Constant != "" {
				computed = append(computed, nativeClassPath{parts: strings.Split(field.Path, "."), class: *field.Constant})
			}
		}
		paths, _ = nativeClassPaths.LoadOrStore(kind.Name, computed)
	}
	for _, path := range paths.([]nativeClassPath) {
		addClassPath(map[string]any(state), path.parts, path.class)
	}
	return state
}

// writeReceipt sends the native transaction receipt and its total.
func (s *Server) writeReceipt(w http.ResponseWriter, status int, changes []change) {
	rows := []resource.Object{}
	for _, change := range changes {
		rows = append(rows, Transaction(change.kind, change.before, change.after))
	}
	w.Header().Set("X-Total-Count", strconv.Itoa(len(rows)))
	s.respond(w, status, rows)
}

// Transaction returns a complete native add, update or deletion receipt row.
func Transaction(kind resource.Type, before, after resource.Object) resource.Object {
	action := "update"
	state := after
	if before == nil {
		action = "add"
	}
	if after == nil {
		action = "delete"
		state = before
	}
	return resource.Object{"_class": resource.Class(kind), "type": action, "handle": state.Str("handle"), "old": NativeState(kind, before), "new": NativeState(kind, after)}
}

func addClassPath(value map[string]any, parts []string, class string) {
	if len(parts) == 1 {
		value[parts[0]] = class
		return
	}
	if name, list := strings.CutSuffix(parts[0], "[]"); list {
		for _, item := range resource.List(value[name]) {
			addClassPath(map[string]any(item), parts[1:], class)
		}
	} else if child := resource.Object(value).Obj(parts[0]); child != nil {
		addClassPath(map[string]any(child), parts[1:], class)
	}
}
