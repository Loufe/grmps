package contract_test

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestFaceTagContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Crop owner")
	source := s.written(t, "", "sources", "create", "--title", "Image provenance")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"))
	file := filepath.Join(t.TempDir(), "image.png")
	writeOCRFixture(t, file)
	media := s.written(t, "", "media", "upload", file, "--to", "person:"+person.Str("handle"))
	s.command(t, "", "media", "faces", "tag", media.Str("handle"), "--person", person.Str("handle"), "--region", "10,20,30,40")
	link := fmt.Sprintf(`media_list={"match":{"ref":%q,"rect":[10,20,30,40]},"value":{"citation_list":[%q],"attribute_list":[{"type":"Detail","value":"retained"}]}}`, media.Str("handle"), citation.Str("handle"))
	s.command(t, "", "people", "edit", person.Str("handle"), "--link-replace", link)
	before := s.stored(t, resource.People, person.Str("handle"))
	result := s.command(t, "", "media", "faces", "tag", media.Str("handle"), "--person", person.Str("handle"), "--region", "11,21,31,41", "--replace-region", "10,20,30,40")
	if result["verified"] != true {
		t.Fatal(result)
	}
	after := s.stored(t, resource.People, person.Str("handle"))
	oldRefs, _, _ := before.ObjectsField("media_list")
	newRefs, _, _ := after.ObjectsField("media_list")
	if len(oldRefs) != 2 || len(newRefs) != 2 || !reflect.DeepEqual(oldRefs[0], newRefs[0]) {
		t.Fatal("changed full-image reference", before, after)
	}
	delete(oldRefs[1], "rect")
	delete(newRefs[1], "rect")
	if !reflect.DeepEqual(oldRefs[1], newRefs[1]) {
		t.Fatal("lost crop evidence metadata", oldRefs, newRefs)
	}
	if repeat := s.command(t, "", "media", "faces", "tag", media.Str("handle"), "--person", person.Str("handle"), "--region", "11,21,31,41"); repeat.Str("outcome") != "unchanged" {
		t.Fatal(repeat)
	}
}
