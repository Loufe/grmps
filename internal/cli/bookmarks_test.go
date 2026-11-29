package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

func TestBookmarkListAndExportResolveDanglingHandles(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	bookmarks := func(args ...string) (resource.Object, error) {
		out, _, err := execute(t, "", append(append(base, "bookmarks"), args...)...)
		if err != nil {
			return nil, err
		}
		var value resource.Object
		err = jsoninput.Decode([]byte(out), &value)
		return value, err
	}
	fake.Seed(t, "people", resource.Object{"handle": "first", "gramps_id": "I0001"})
	fake.SeedBookmarks(t, "people", "gone", "first")
	list, err := bookmarks("list", "person")
	if err != nil || list.Str("namespace") != "people" || !reflect.DeepEqual(list["dangling"], []any{"gone"}) || resource.List(list["bookmarks"])[1].Str("gramps_id") != "I0001" {
		t.Fatal(list, err)
	}
	commandText(t, base, []string{"bookmarks", "list", "person"}, "people (2)", "I0001", "Missing records: 1")
	commandText(t, base, []string{"bookmarks", "get", "person", "I0001"}, "I0001", "Bookmarked:", "true")
	all, err := bookmarks("list")
	if err != nil || len(resource.List(all["namespaces"])) != len(resource.Types)-1 || len(all.Obj("unresolved")) != 0 {
		t.Fatal(all, err)
	}
	path := filepath.Join(t.TempDir(), "bookmarks.json")
	if _, err := bookmarks("export", "--tree", "other-tree", "--output", path); err == nil {
		t.Fatal("exported bookmarks for another tree")
	}
	report, err := bookmarks("export", "--tree", "fake-tree", "--output", path)
	if err != nil || !reflect.DeepEqual(report.Obj("dangling")["people"], []any{"gone"}) {
		t.Fatal(report, err)
	}
	textPath := filepath.Join(t.TempDir(), "browser.json")
	commandText(t, base, []string{"bookmarks", "export", "--tree", "fake-tree", "--output", textPath}, "fake-tree", textPath, "Bookmarks (")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lists, err := endpoint.BrowserBookmarks(data, "fake-tree")
	if err != nil || !reflect.DeepEqual(lists["people"], []string{"gone", "first"}) {
		t.Fatal("export is not a browser bookmark file", string(data), err)
	}
	if _, err := bookmarks("export", "--tree", "fake-tree", "--output", path); err == nil {
		t.Fatal("export overwrote an existing file")
	}
}
