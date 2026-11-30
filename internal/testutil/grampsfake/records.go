package grampsfake

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// recordQuery rejects parameters the fake does not implement. profile=self
// returns any profile seeded with the record; the fake never computes profiles.
func (s *Server) recordQuery(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	query := r.URL.Query()
	for key := range query {
		if !slices.Contains([]string{"gramps_id", "keys", "pagesize", "page", "rules", "backlinks", "handles"}, key) && (key != "profile" || query.Get(key) != "self") || r.Method != "GET" {
			s.failure(w, 400, "unsupported fake query: "+key)
			return nil, false
		}
	}
	return query, true
}

func (s *Server) recordGet(kind resource.Type) func(http.ResponseWriter, *http.Request, []byte) {
	return func(w http.ResponseWriter, r *http.Request, _ []byte) {
		query, ok := s.recordQuery(w, r)
		if !ok {
			return
		}
		handle := r.PathValue("handle")
		i := s.index(kind.Name, handle)
		if i < 0 {
			s.recordNotFound(w)
			return
		}
		record := clone(s.records[kind.Name][i])
		etag := recordETag(record)
		if query.Get("backlinks") == "true" {
			record["backlinks"] = s.backlinks(kind, handle)
		}
		if len(query) > 0 {
			// Any other read serves a hash of its body, which a PUT refuses
			// as If-Match (api/resources/emit.py:88-93).
			data, _ := json.Marshal(record)
			digest := sha256.Sum256(data)
			etag = hex.EncodeToString(digest[:])
		}
		w.Header().Set("ETag", strconv.Quote(etag))
		s.encode(w, record)
	}
}

// recordETag is the validator a plain record GET serves and a PUT checks
// If-Match against, a hash of the stored record as the pinned server hashes
// its native serialization (api/resources/util.py:2005-2008), never equal to
// the hash of a response body.
func recordETag(record resource.Object) string {
	data, _ := json.Marshal(record)
	digest := sha256.Sum256(append([]byte("native "), data...))
	return hex.EncodeToString(digest[:])
}

// matchesIfMatch reports whether every strong validator in the If-Match
// header names record, as the pinned server requires before an update
// (api/resources/base.py:380-383); werkzeug ignores weak ones.
func matchesIfMatch(r *http.Request, record resource.Object) bool {
	for field := range strings.SplitSeq(r.Header.Get("If-Match"), ",") {
		field = strings.TrimSpace(field)
		if field != "" && !strings.HasPrefix(field, "W/") && strings.Trim(field, `"`) != recordETag(record) {
			return false
		}
	}
	return true
}

// A missing record uses Flask-Smorest's bare abort response (base.py).
func (s *Server) recordNotFound(w http.ResponseWriter) {
	s.respond(w, http.StatusNotFound, resource.Object{"code": http.StatusNotFound, "status": http.StatusText(http.StatusNotFound)})
}

func (s *Server) recordList(kind resource.Type) func(http.ResponseWriter, *http.Request, []byte) {
	return func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if query, ok := s.recordQuery(w, r); ok {
			s.list(w, kind, query)
		}
	}
}

func (s *Server) recordDelete(kind resource.Type) func(http.ResponseWriter, *http.Request, []byte) {
	return func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if _, ok := s.recordQuery(w, r); !ok {
			return
		}
		handle := r.PathValue("handle")
		i := s.index(kind.Name, handle)
		if i < 0 {
			s.recordNotFound(w)
			return
		}
		before := clone(s.records[kind.Name][i])
		changes := []change{}
		if kind == resource.Notes {
			changes = s.removeNoteReferences(handle)
		}
		changes = append(changes, change{kind, before, nil})
		s.commit("Delete "+resource.Class(kind), changes)
		s.records[kind.Name] = slices.Delete(s.records[kind.Name], i, i+1)
		delete(s.files, handle)
		s.writeReceipt(w, http.StatusOK, changes)
	}
}

// recordWrite creates a record at the collection endpoint or updates one at
// its handle endpoint.
func (s *Server) recordWrite(kind resource.Type) func(http.ResponseWriter, *http.Request, []byte) {
	return func(w http.ResponseWriter, r *http.Request, body []byte) {
		if _, ok := s.recordQuery(w, r); !ok {
			return
		}
		handle := r.PathValue("handle")
		if i := s.index(kind.Name, handle); r.Method == "PUT" && i >= 0 && !matchesIfMatch(r, s.records[kind.Name][i]) {
			s.failure(w, http.StatusPreconditionFailed, "Resource does not match provided ETag")
			return
		}
		var record resource.Object
		if jsoninput.Decode(body, &record) != nil {
			s.failure(w, 400, "expected a JSON record")
			return
		}
		if record == nil {
			s.failure(w, 400, "Empty object")
			return
		}
		if record.Str("handle") == "" {
			s.failure(w, 400, "expected a JSON record with a handle")
			return
		}
		if class, found := record["_class"]; found && class != any(resource.Class(kind)) {
			s.failure(w, 400, "Wrong object type")
			return
		}
		if !s.accepted(w, kind, record, "object") {
			return
		}
		i := s.index(kind.Name, record.Str("handle"))
		if r.Method == "POST" && i >= 0 {
			s.failure(w, 400, "Error while adding object")
			return
		}
		if r.Method == "PUT" && (handle != record.Str("handle") || i < 0) {
			s.failure(w, 400, "update requires an existing, matching handle")
			return
		}
		var before resource.Object
		if i >= 0 {
			before = clone(s.records[kind.Name][i])
		}
		changes := s.storeRecord(kind, record, before)
		description := "New " + resource.Class(kind)
		if before != nil {
			description = "Edit " + resource.Class(kind)
		}
		s.commit(description, changes)
		status := http.StatusOK
		if r.Method == "POST" {
			status = http.StatusCreated
		}
		s.writeReceipt(w, status, changes)
	}
}

// Typed family endpoints maintain person links in the same server transaction.
// familyLinks returns the changed people.
func (s *Server) familyLinks(before, after resource.Object) []change {
	people := resource.People
	changes := []change{}
	children := func(family resource.Object) []string {
		handles := []string{}
		for _, child := range resource.List(family["child_ref_list"]) {
			handles = append(handles, child.Str("ref"))
		}
		return handles
	}
	for _, group := range []struct {
		list        string
		old, wanted []string
	}{
		{"family_list", []string{before.Str("father_handle"), before.Str("mother_handle")}, []string{after.Str("father_handle"), after.Str("mother_handle")}},
		{"parent_family_list", children(before), children(after)},
	} {
		seen := map[string]bool{}
		for _, handle := range append(group.old, group.wanted...) {
			if handle == "" || seen[handle] {
				continue
			}
			seen[handle] = true
			i := s.index("people", handle)
			if i < 0 {
				continue
			}
			person := clone(s.records["people"][i])
			add, remove := []string{}, []string{}
			if slices.Contains(group.wanted, handle) {
				add = append(add, after.Str("handle"))
			} else {
				remove = append(remove, after.Str("handle"))
			}
			if err := resource.EditHandleList(person, group.list, add, remove); err != nil {
				panic(err)
			}
			if !reflect.DeepEqual(s.records["people"][i], person) {
				s.change++
				person["change"] = json.Number(strconv.Itoa(s.change))
				previous := s.records["people"][i]
				s.records["people"][i] = person
				// A person in both groups changes once per group; keep its
				// first state and final state in one change row.
				if j := slices.IndexFunc(changes, func(c change) bool { return c.after.Str("handle") == handle }); j >= 0 {
					changes[j].after = clone(person)
				} else {
					changes = append(changes, change{people, clone(previous), clone(person)})
				}
			}
		}
	}
	return changes
}

func stripClasses(value any) {
	switch v := value.(type) {
	case map[string]any:
		delete(v, "_class")
		for _, item := range v {
			stripClasses(item)
		}
	case []any:
		for _, item := range v {
			stripClasses(item)
		}
	}
}

func (s *Server) list(w http.ResponseWriter, kind resource.Type, query url.Values) {
	var tag string
	if rules := query.Get("rules"); rules != "" {
		var filter resource.Object
		if jsoninput.Decode([]byte(rules), &filter) != nil || len(resource.List(filter["rules"])) != 1 {
			s.failure(w, 400, "unsupported fake filter")
			return
		}
		rule := resource.List(filter["rules"])[0]
		values, _ := rule["values"].([]any)
		if rule.Str("name") != "HasTag" || len(values) != 1 {
			s.failure(w, 400, "fake only supports one HasTag rule")
			return
		}
		for _, record := range s.records["tags"] {
			if record["name"] == values[0] {
				tag = record.Str("handle")
			}
		}
	}
	result := []resource.Object{}
	for _, record := range s.records[kind.Name] {
		if handles := query.Get("handles"); handles != "" && !slices.Contains(strings.Split(handles, ","), record.Str("handle")) {
			continue
		}
		if id := query.Get("gramps_id"); id != "" && record.Str("gramps_id") != id {
			continue
		}
		if query.Get("rules") != "" {
			tags, _ := record["tag_list"].([]any)
			if tag == "" || !slices.Contains(tags, any(tag)) {
				continue
			}
		}
		copy := clone(record)
		if query.Get("backlinks") == "true" {
			copy["backlinks"] = s.backlinks(kind, record.Str("handle"))
		}
		result = append(result, copy)
	}
	// Lists are ordered by Gramps ID, tags by name, collated for the locale
	// with ties in handle order (api/resources/base.py:619-621,670).
	if query.Get("handles") == "" && query.Get("gramps_id") == "" {
		key, order := "gramps_id", collate.New(language.Und)
		if kind == resource.Tags {
			key = "name"
		}
		slices.SortFunc(result, func(a, b resource.Object) int {
			return cmp.Or(order.CompareString(a.Str(key), b.Str(key)), strings.Compare(a.Str("handle"), b.Str("handle")))
		})
	}
	if keys := query.Get("keys"); keys != "" {
		for i, record := range result {
			selected := resource.Object{}
			for _, key := range strings.Split(keys, ",") {
				if value, ok := record[key]; ok {
					selected[key] = value
				}
			}
			result[i] = selected
		}
	}
	s.page(w, query, result)
}

func (s *Server) backlinks(kind resource.Type, handle string) map[string]any {
	links := map[string]any{}
	for _, source := range resource.Types {
		for _, other := range s.records[source.Name] {
			if len(resource.ReferenceLocations(other, kind, handle)) > 0 {
				items, _ := links[source.Singular].([]string)
				links[source.Singular] = append(items, other.Str("handle"))
			}
		}
	}
	return links
}

// removeNoteReferences removes a deleted note from every owner's note lists,
// leaving styled links, as the server's note deletion does (gramps-web-api
// v3.26.0 api/resources/delete.py:268-359).
func (s *Server) removeNoteReferences(handle string) []change {
	changes := []change{}
	for _, owner := range resource.Types {
		for i, record := range s.records[owner.Name] {
			after, err := resource.WithoutListReferences(record, resource.Notes, handle)
			if err != nil {
				panic(err)
			}
			if len(resource.ReferenceLocations(after, resource.Notes, handle)) == len(resource.ReferenceLocations(record, resource.Notes, handle)) {
				continue
			}
			s.change++
			after["change"] = json.Number(strconv.Itoa(s.change))
			s.records[owner.Name][i] = after
			changes = append(changes, change{owner, clone(record), clone(after)})
		}
	}
	return changes
}

// storeRecord stores a written record and returns its change followed by the
// people whose family links the server maintained.
func (s *Server) storeRecord(kind resource.Type, record, before resource.Object) []change {
	collection := kind.Name
	i := s.index(collection, record.Str("handle"))
	if kind.HasIDs() && record.Str("gramps_id") == "" {
		for {
			s.nextID[collection]++
			record["gramps_id"] = fmt.Sprintf("%s%04d", kind.IDPrefix(), s.nextID[collection])
			if !slices.ContainsFunc(s.records[collection], func(r resource.Object) bool { return r["gramps_id"] == record["gramps_id"] }) {
				break
			}
		}
	}
	stripClasses(map[string]any(record))
	s.change++
	record["change"] = json.Number(strconv.Itoa(s.change))
	if i < 0 {
		s.records[collection] = append(s.records[collection], record)
	} else {
		s.records[collection][i] = record
	}
	changes := []change{{kind, before, clone(record)}}
	if kind == resource.Families {
		changes = append(changes, s.familyLinks(before, record)...)
	}
	return changes
}

func (s *Server) createObjects(w http.ResponseWriter, _ *http.Request, body []byte) {
	var objects []resource.Object
	if jsoninput.Decode(body, &objects) != nil || len(objects) == 0 {
		s.failure(w, 400, "expected new objects")
		return
	}
	kinds := make([]resource.Type, len(objects))
	seen := map[string]bool{}
	for i, record := range objects {
		class, _ := record["_class"].(string)
		kind, ok := resource.Find(strings.ToLower(class))
		if !ok || resource.Class(kind) != class {
			s.failure(w, 400, "Error while processing objects: unknown object class")
			return
		}
		if !s.accepted(w, kind, record, "objects") {
			return
		}
		key := kind.Name + "/" + record.Str("handle")
		if record.Str("handle") == "" || seen[key] || s.index(kind.Name, record.Str("handle")) >= 0 {
			s.failure(w, 400, "Error while adding object")
			return
		}
		seen[key] = true
		kinds[i] = kind
	}
	changes := []change{}
	for i, record := range objects {
		changes = append(changes, s.storeRecord(kinds[i], record, nil)...)
	}
	s.commit("Add objects", changes)
	s.writeReceipt(w, http.StatusCreated, changes)
}
