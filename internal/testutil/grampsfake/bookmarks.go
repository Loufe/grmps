package grampsfake

import (
	"net/http"
	"slices"

	"github.com/Loufe/grmps/internal/resource"
)

// bookmarkCatalog serves the native catalog, which lists every namespace.
func (s *Server) bookmarkCatalog(w http.ResponseWriter, _ *http.Request, _ []byte) {
	catalog := resource.Object{}
	for _, kind := range resource.Types {
		if kind != resource.Tags {
			catalog[kind.Name] = append([]string{}, s.bookmarks[kind.Name]...)
		}
	}
	s.encode(w, catalog)
}

// bookmarkEdit appends or removes one handle.
func (s *Server) bookmarkEdit(w http.ResponseWriter, r *http.Request, _ []byte) {
	namespace, handle := r.PathValue("namespace"), r.PathValue("handle")
	kind, found := resource.Find(namespace)
	if !found || kind.Name != namespace || kind == resource.Tags {
		s.failure(w, 404, "unsupported fake bookmark endpoint")
		return
	}
	list := slices.Clone(s.bookmarks[namespace])
	if r.Method == "PUT" {
		if !slices.Contains(list, handle) {
			if s.index(namespace, handle) < 0 {
				s.failure(w, http.StatusNotFound, "Object does not exist")
				return
			}
			list = append(list, handle)
		}
	} else {
		index := slices.Index(list, handle)
		if index < 0 {
			s.failure(w, http.StatusNotFound, "Bookmark does not exist")
			return
		}
		list = slices.Delete(list, index, index+1)
	}
	s.bookmarks[namespace] = list
	w.WriteHeader(200)
}
