package grampsfake

import (
	"crypto/md5"
	"fmt"
	"net/http"
	"slices"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func (s *Server) mediaUpload(w http.ResponseWriter, r *http.Request, body []byte) {
	if _, ok := s.recordQuery(w, r); !ok {
		return
	}
	s.nextID["media"]++
	handle := fmt.Sprintf("media-%d", s.nextID["media"])
	record := resource.Object{"handle": handle, "gramps_id": fmt.Sprintf("O%04d", s.nextID["media"]), "mime": r.Header.Get("Content-Type"), "path": fmt.Sprintf("%x", md5.Sum(body)), "checksum": fmt.Sprintf("%x", md5.Sum(body)), "citation_list": []any{}, "attribute_list": []any{}}
	s.records["media"] = append(s.records["media"], record)
	s.files[handle] = slices.Clone(body)
	s.commit("Add media", []change{{resource.Media, nil, clone(record)}})
	s.respond(w, http.StatusCreated, []resource.Object{Transaction(resource.Media, nil, record)})
}

func (s *Server) mediaFile(w http.ResponseWriter, r *http.Request, _ []byte) {
	data, ok := s.files[r.PathValue("handle")]
	if !ok {
		s.failure(w, 404, "media file not found")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	testcheck.Check(s.t).Result(w.Write(data))
}
