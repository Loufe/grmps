package contract_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNativeBookmarkCRUD(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	first := s.written(t, "", "people", "create", "--given", "First", "--surname", "Synthetic")
	second := s.written(t, "", "people", "create", "--given", "Second", "--surname", "Synthetic")
	before := s.stored(t, resource.People, first.Str("handle"))
	preview := s.command(t, "", "bookmarks", "add", "person", first.Str("gramps_id"), "--dry-run")
	added := s.command(t, "", "bookmarks", "add", "people", first.Str("handle"), "--expect", preview.Str("review_hash"))
	if added["verified"] != true {
		t.Fatal("native addition not verified", added)
	}
	s.confirmed(t, "", "bookmarks", "add", "people", second.Str("handle"))
	repeat := s.confirmed(t, "", "bookmarks", "add", "people", first.Str("gramps_id"))
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("bookmark no-op dispatched", repeat)
	}
	list := s.command(t, "", "bookmarks", "list", "people")
	entries, _, err := list.ObjectsField("bookmarks")
	if err != nil || len(entries) != 2 || entries[0].Str("handle") != first.Str("handle") || entries[1].Str("gramps_id") != second.Str("gramps_id") || entries[0]["dangling"] != false {
		t.Fatal("native bookmark order or resolution lost", list, err)
	}
	member := s.command(t, "", "bookmarks", "get", "people", first.Str("gramps_id"))
	if member["bookmarked"] != true {
		t.Fatal("ID membership failed", member)
	}
	deleted := s.command(t, "", "bookmarks", "delete", "people", first.Str("gramps_id"))
	if deleted["verified"] != true || !reflect.DeepEqual(deleted.Obj("result")["before"], []any{first.Str("handle"), second.Str("handle")}) {
		t.Fatal("unreviewed deletion did not report the list before it", deleted)
	}
	repeat = s.confirmed(t, "", "bookmarks", "delete", "people", first.Str("handle"))
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("absent deletion dispatched", repeat)
	}
	if !reflect.DeepEqual(before, s.stored(t, resource.People, first.Str("handle"))) {
		t.Fatal("bookmark mutation changed native record evidence")
	}
	_, tree, err := endpoint.Binding(t.Context(), s.client)
	if err != nil {
		t.Fatal(err)
	}
	exported := filepath.Join(t.TempDir(), "exported.json")
	s.command(t, "", "bookmarks", "export", "--tree", tree, "--output", exported)
	if data, err := os.ReadFile(exported); err != nil || !strings.Contains(string(data), second.Str("handle")) {
		t.Fatal("browser export lost the native list", string(data), err)
	}
	browser := filepath.Join(t.TempDir(), "browser.json")
	data, _ := resource.Encode(resource.Object{tree: map[string]any{"people": []string{first.Str("handle"), second.Str("handle")}}})
	if err := os.WriteFile(browser, data, 0o600); err != nil {
		t.Fatal(err)
	}
	preview = s.command(t, "", "bookmarks", "import", browser, "--tree", tree, "--dry-run")
	imported := s.command(t, "", "bookmarks", "import", browser, "--tree", tree, "--expect", preview.Str("review_hash"))
	list = s.command(t, "", "bookmarks", "list", "people")
	entries, _, err = list.ObjectsField("bookmarks")
	if imported["verified"] != true || err != nil || len(entries) != 2 || entries[0].Str("handle") != second.Str("handle") || entries[1].Str("handle") != first.Str("handle") {
		t.Fatal("browser import did not append in file order", imported, list, err)
	}
	var catalog resource.Object
	testcheck.Require(t).Error(jsoninput.Decode(s.run(t, "", "bookmarks", "list"), &catalog))
	if catalog["complete"] != true {
		t.Fatal("native catalog incomplete", catalog)
	}
}
